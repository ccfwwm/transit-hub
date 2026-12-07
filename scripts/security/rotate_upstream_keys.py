"""Emergency upstream rotation using existing TransitHub sessions.

Run on the monitor host. Default mode only inspects; --replace creates and
updates keys, and --revoke requires a separate target-DB verification receipt.
Never prints credentials. Protected checkpoints enable recovery after failures.
"""
import argparse, concurrent.futures, datetime, hashlib, json, os, pathlib
import secrets, ssl, subprocess, threading, time, urllib.request, urllib.error,re

ROOT=pathlib.Path('/root/incident-response-20261115-usvc/emergency-20261116')
LOCK=threading.Lock()
DB='transit-hub-postgres-1'
UA='Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/136.0.0.0 Safari/537.36'
def md5(s):return hashlib.md5(s.encode()).hexdigest()
def quoted(x):return "'"+str(x).replace("'","''")+"'"
def sql(q):
 p=subprocess.run(['docker','exec','-i',DB,'psql','-XqAt','-v','ON_ERROR_STOP=1','-U','transithub','-d','transithub'],input=q,text=True,capture_output=True,timeout=45)
 if p.returncode:raise RuntimeError('monitor_database_error')
 return json.loads(p.stdout) if p.stdout.strip() else None
class SafeRedirect(urllib.request.HTTPRedirectHandler):
 def redirect_request(self,req,fp,code,msg,headers,newurl):raise RuntimeError('redirect_refused')
class APIError(Exception):
 def __init__(self,code):self.code=code;super().__init__('http_'+str(code))
def request(session,path,method='GET',body=None):
 base=session['BaseURL'].rstrip('/')
 if not base.startswith('https://'):raise RuntimeError('non_https_origin_refused')
 headers={'Accept':'application/json','User-Agent':UA}
 if session.get('AdminAPIKey'):headers['x-api-key']=session['AdminAPIKey']
 if session.get('AccessToken'):headers['Authorization']=(session.get('TokenType') or 'Bearer')+' '+session['AccessToken']
 if session.get('Cookie'):headers['Cookie']=session['Cookie']
 if session.get('UserID'):headers['New-Api-User']=str(session['UserID'])
 if body is not None:headers['Content-Type']='application/json'
 req=urllib.request.Request(base+path,headers=headers,data=json.dumps(body).encode() if body is not None else None,method=method)
 ctx=ssl._create_unverified_context() if session.get('InsecureSkipTLS') else ssl.create_default_context()
 opener=urllib.request.build_opener(SafeRedirect(),urllib.request.HTTPSHandler(context=ctx))
 try:
  with opener.open(req,timeout=22) as r:data=r.read(12_000_000)
 except urllib.error.HTTPError as e:raise APIError(e.code) from None
 except (OSError,ValueError):raise RuntimeError('network_or_tls_error') from None
 if not data:return {}
 try:j=json.loads(data)
 except ValueError:raise RuntimeError('invalid_json_response') from None
 if isinstance(j,dict) and (j.get('success') is False or j.get('code') not in (None,0,200)):
  msg=re.sub(r'[A-Za-z0-9_.-]{24,}','[REDACTED]',str(j.get('message','')))[:120]
  raise RuntimeError('application_rejected:'+msg)
 return j
def record(j):return j.get('data',j) if isinstance(j,dict) else j
def items(j):
 d=record(j)
 if isinstance(d,list):return d
 if isinstance(d,dict):
  for k in ['items','list','records','accounts']:
   if isinstance(d.get(k),list):return d[k]
 raise RuntimeError('invalid_list_response')
def list_keys(s,platform):
 out=[];seen=set()
 for page in range(1,101):
  path=('/api/v1/keys?page='+str(page)+'&page_size=100') if platform=='sub2api' else ('/api/token/?p='+str(page)+'&page_size=100')
  j=request(s,path);batch=items(j);new=[x for x in batch if str(x['id']) not in seen]
  if batch and not new:raise RuntimeError('pagination_repeated')
  out+=new;seen.update(str(x['id']) for x in new)
  d=record(j);total=d.get('total') if isinstance(d,dict) else None
  if not batch or (total is not None and len(out)>=int(total)) or isinstance(d,list):return out
 raise RuntimeError('pagination_incomplete')
def refresh(s,site=None,state=None):
 old=s.get('AccessToken','')
 if s.get('Platform')=='sub2api' and s.get('RefreshToken'):
  d=record(request(s,'/api/v1/auth/refresh','POST',{'refresh_token':s['RefreshToken']}))
  s=dict(s);s['AccessToken']=d['access_token'];s['RefreshToken']=d.get('refresh_token',s['RefreshToken']);s['TokenType']=d.get('token_type','Bearer');s['ExpiresAt']=int(time.time()*1000)+int(d.get('expires_in',3600))*1000
 elif s.get('Platform')=='newapi' and s.get('Cookie'):
  d=record(request(s,'/api/user/auth/refresh','POST'));s=dict(s);s['AccessToken']=d.get('access_token',d.get('token',''))
  if not s['AccessToken']:raise RuntimeError('session_refresh_failed')
 else:raise RuntimeError('session_expired_relogin_required')
 if site:
  sql('UPDATE upstream_sites SET session='+quoted(json.dumps(s))+'::jsonb,updated_at=now() WHERE id='+quoted(site)+' AND coalesce(session->>\'AccessToken\',\'\')='+quoted(old))
 if state:
  sql('UPDATE my_site_states SET session='+quoted(json.dumps(s))+'::jsonb,updated_at=now() WHERE user_id='+quoted(state[0])+' AND admin_account_id='+quoted(state[1])+' AND coalesce(session->>\'AccessToken\',\'\')='+quoted(old))
 return s
def authenticated_list(site):
 s=site['session']
 try:return s,list_keys(s,site['platform'])
 except APIError as e:
  if e.code!=401:raise
  # Reload a session that the application may already have refreshed.
  fresh=sql('SELECT session FROM upstream_sites WHERE id='+quoted(site['id']))
  if fresh.get('AccessToken')!=s.get('AccessToken'):
   s=fresh
   try:return s,list_keys(s,site['platform'])
   except APIError as e:
    if e.code!=401:raise
  s=refresh(s,site=site['id']);return s,list_keys(s,site['platform'])
def safe_save(name,value):
 ROOT.mkdir(parents=True,exist_ok=True,mode=0o700)
 p=ROOT/name;tmp=ROOT/(name+'.tmp');fd=os.open(tmp,os.O_WRONLY|os.O_CREAT|os.O_TRUNC,0o600)
 with os.fdopen(fd,'w') as f:json.dump(value,f)
 os.replace(tmp,p)
def public(state):
 return {k:v for k,v in state.items() if k not in ['old_key','new_key','session','old_record']}
def metadata(a):
 keys=['id','name','platform','type','priority','concurrency','rate_multiplier','status','schedulable','proxy_id']
 return {k:a.get(k) for k in keys}|{'group_ids':sorted(g['id'] for g in a.get('groups',[])),'credentials':a.get('credentials',{})}
def replace_one(site,conn,old,session,targets,admin):
 file='rotation-'+conn['id']+'.json';path=ROOT/file
 if path.exists():return json.loads(path.read_text())
 state={'connection_id':conn['id'],'site_id':site['id'],'site':site['base_url'],'platform':site['platform'],'old_key_id':str(old['id']),'old_fingerprint':md5(conn['upstream_key']),'target_account_ids':[x['id'] for x in targets],'stage':'planned','old_key':conn['upstream_key'],'old_record':old}
 safe_save(file,state)
 try:
  if site['platform']=='sub2api':
   if old.get('key')!=conn['upstream_key']:raise RuntimeError('upstream_key_value_mismatch')
   if str(old.get('group_id'))!=str(conn['upstream_group_id']):raise RuntimeError('upstream_group_mismatch')
   if old.get('expires_at') or float(old.get('quota') or 0):raise RuntimeError('finite_quota_or_expiry_requires_manual_rotation')
   body={k:old[k] for k in ['name','group_id','ip_whitelist','ip_blacklist','rate_limit_5h','rate_limit_1d','rate_limit_7d'] if old.get(k) is not None}
   body['name']=(old.get('name') or 'ZeroWall Science')[:65]+'-rot-'+secrets.token_hex(3)
   d=record(request(session,'/api/v1/keys','POST',body));key=d['key'];newid=str(d['id'])
  else:
   actual=record(request(session,'/api/token/'+str(old['id'])+'/key','POST')).get('key','')
   if actual.removeprefix('sk-')!=conn['upstream_key'].removeprefix('sk-'):raise RuntimeError('upstream_key_value_mismatch')
   if str(old.get('group',''))!=str(conn['upstream_group_id']):state['monitor_group_metadata_drift']=True
   name=(old.get('name') or 'ZeroWall Science')[:15]+'-rot-'+secrets.token_hex(3)
   body={k:old[k] for k in ['remain_quota','unlimited_quota','expired_time','model_limits_enabled','model_limits','allow_ips','group','cross_group_retry'] if k in old};body['name']=name
   state['requested_name']=name;state['operation']='create_token';safe_save(file,state)
   request(session,'/api/token/','POST',body)
   created=[x for x in list_keys(session,'newapi') if x.get('name')==name]
   if len(created)!=1:raise RuntimeError('new_token_lookup_ambiguous')
   newid=str(created[0]['id']);key=record(request(session,'/api/token/'+newid+'/key','POST')).get('key','')
   if conn['upstream_key'].startswith('sk-') and not key.startswith('sk-'):key='sk-'+key
  if not key or len(key)<16:raise RuntimeError('invalid_new_key')
  state.update(new_key=key,new_key_id=newid,new_fingerprint=md5(key),stage='created');safe_save(file,state)
  patched=[]
  for target in targets:
   account=record(request(admin,'/api/v1/admin/accounts/'+str(target['id'])))
   before=metadata(account);creds=dict(account['credentials']);creds['api_key']=key
   request(admin,'/api/v1/admin/accounts/'+str(target['id']),'PUT',{'credentials':creds})
   after=metadata(record(request(admin,'/api/v1/admin/accounts/'+str(target['id']))))
   if before!=after:raise RuntimeError('account_policy_changed_review_required')
   patched.append(target['id']);state['patched_ids']=patched;safe_save(file,state)
  # Every connection holding the identical original secret must follow the replacement.
  sql('UPDATE real_connections SET upstream_key='+quoted(key)+',upstream_key_id='+quoted(newid)+' WHERE md5(upstream_key)='+quoted(state['old_fingerprint'])+' AND upstream_site_id='+quoted(site['id']))
  state['stage']='replaced_pending_target_db_verification';safe_save(file,state)
 except Exception as e:
  state['error']=str(e) if isinstance(e,(RuntimeError,APIError)) else type(e).__name__;safe_save(file,state)
 return state
def run(mode):
 snapshot=json.loads((ROOT/'target-snapshot.json').read_text());targets=snapshot['accounts']
 sites=sql("SELECT coalesce(json_agg(s),'[]') FROM upstream_sites s")
 conns=sql("SELECT coalesce(json_agg(r),'[]') FROM real_connections r")
 states=sql("SELECT coalesce(json_agg(s),'[]') FROM my_site_states s")
 admin_state=next(s for s in states if s['base_url'].rstrip('/')=='https://code.aicodeme.xyz');admin=admin_state['session']
 if (ROOT/'emergency-admin.json').exists():admin=json.loads((ROOT/'emergency-admin.json').read_text())
 try:request(admin,'/api/v1/admin/accounts?page=1&page_size=1')
 except APIError as e:
  if e.code!=401:raise
  admin=refresh(admin,state=(admin_state['user_id'],admin_state['admin_account_id']))
 if mode=='revoke':
  verified=json.loads((ROOT/'target-verification.json').read_text());results=[]
  for path in sorted(ROOT.glob('rotation-*.json')):
   state=json.loads(path.read_text())
   if state.get('stage')=='old_key_revoked':results.append(public(state));continue
   ids=state.get('target_account_ids',[])
   if state.get('stage')!='replaced_pending_target_db_verification' or not ids or any(verified.get(str(i))!=state['new_fingerprint'] for i in ids):results.append(public(state));continue
   site=next(s for s in sites if s['id']==state['site_id'])
   try:
    session,existing=authenticated_list(site)
    if any(str(x['id'])==state['old_key_id'] for x in existing):request(session,('/api/v1/keys/' if site['platform']=='sub2api' else '/api/token/')+state['old_key_id'],'DELETE')
    assert all(str(x['id'])!=state['old_key_id'] for x in list_keys(session,site['platform']))
    state['stage']='old_key_revoked';state.pop('error',None);safe_save(path.name,state)
   except Exception as e:state['revoke_error']=str(e) if isinstance(e,(RuntimeError,APIError)) else type(e).__name__;safe_save(path.name,state)
   results.append(public(state))
 else:
  def site_work(site):
   relevant=[c for c in conns if c['upstream_site_id']==site['id']];result=[]
   if not relevant:return result
   try:session,keys=authenticated_list(site)
   except Exception as e:return [{'site':site['base_url'],'site_id':site['id'],'stage':'unavailable','reason':str(e) if isinstance(e,(RuntimeError,APIError)) else type(e).__name__}]
   for conn in relevant:
    target=next((a for a in targets if str(a['id'])==conn['admin_account_id']),None)
    if not target or target['fingerprint']!=md5(conn['upstream_key']):
     result.append({'connection_id':conn['id'],'site':site['base_url'],'target_account_ids':[int(conn['admin_account_id'])] if conn['admin_account_id'].isdigit() else [],'stage':'skipped','reason':'target_missing_or_key_mismatch'});continue
    old=next((k for k in keys if str(k['id'])==conn['upstream_key_id']),None)
    if not old:result.append({'site':site['base_url'],'target_account_ids':[target['id']],'stage':'skipped','reason':'old_key_not_found'});continue
    related=[a for a in targets if a['fingerprint']==target['fingerprint']]
    if mode=='inspect':result.append({'site':site['base_url'],'target_account_ids':[a['id'] for a in related],'stage':'ready','old_key_id':str(old['id'])});continue
    result.append(public(replace_one(site,conn,old,session,related,admin)))
   with LOCK:safe_save('site-result-'+site['id']+'.json',result)
   return result
  results=[]
  with concurrent.futures.ThreadPoolExecutor(max_workers=3) as pool:
   for r in pool.map(site_work,sites):results+=r
 output={'utc':datetime.datetime.now(datetime.timezone.utc).isoformat(),'mode':mode,'results':results};safe_save('upstream-'+mode+'-summary.json',output);print(json.dumps(output))
if __name__=='__main__':
 p=argparse.ArgumentParser();p.add_argument('--replace',action='store_true');p.add_argument('--revoke',action='store_true');a=p.parse_args();run('revoke' if a.revoke else 'replace' if a.replace else 'inspect')
