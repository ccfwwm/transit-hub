import importlib.util,json,pathlib,tempfile,unittest
from unittest.mock import patch
spec=importlib.util.spec_from_file_location('rotation',pathlib.Path(__file__).with_name('rotate_upstream_keys.py'));m=importlib.util.module_from_spec(spec);spec.loader.exec_module(m)
class RotationSafety(unittest.TestCase):
 def test_replace_preserves_credentials_and_never_deletes_before_db_verification(self):
  with tempfile.TemporaryDirectory() as tmp,patch.object(m,'ROOT',pathlib.Path(tmp)):
   calls=[];new='sk-new-random-value-for-test';oldkey='sk-old-random-value-for-test'
   account={'id':12,'name':'existing','credentials':{'base_url':'https://upstream.test','model_mapping':{'a':'b'},'pool_mode':'none'},'groups':[{'id':7}],'priority':5,'schedulable':False}
   def api(session,path,method='GET',body=None):
    calls.append((path,method,body))
    if method=='POST':return {'data':{'id':99,'key':new}}
    return {'data':account}
   with patch.object(m,'request',api),patch.object(m,'sql',lambda q:None):
    out=m.replace_one({'id':'s','base_url':'https://upstream.test','platform':'sub2api'},{'id':'c','upstream_key':oldkey,'upstream_group_id':'3'},{'id':1,'key':oldkey,'name':'old','group_id':3},{},[{'id':12}],{})
   self.assertEqual(out['stage'],'replaced_pending_target_db_verification')
   self.assertFalse(any(c[1]=='DELETE' for c in calls))
   payload=next(c[2] for c in calls if c[1]=='PUT')
   self.assertEqual(payload,{'credentials':account['credentials']|{'api_key':new}})
   self.assertNotIn(new,json.dumps(m.public(out)));self.assertNotIn(oldkey,json.dumps(m.public(out)))
 def test_checkpoint_prevents_duplicate_key_creation(self):
  with tempfile.TemporaryDirectory() as tmp,patch.object(m,'ROOT',pathlib.Path(tmp)):
   (m.ROOT/'rotation-c.json').write_text(json.dumps({'stage':'created','new_key_id':'9'}))
   with patch.object(m,'request',side_effect=AssertionError('must not create twice')):
    self.assertEqual(m.replace_one({}, {'id':'c'}, {}, {}, [], {})['new_key_id'],'9')
 def test_redirects_are_rejected(self):
  with self.assertRaisesRegex(RuntimeError,'redirect_refused'):m.SafeRedirect().redirect_request(None,None,302,'',{},'https://other.test')
if __name__=='__main__':unittest.main()
