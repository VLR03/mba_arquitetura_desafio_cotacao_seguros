import time,urllib.request as u,json,datetime,urllib.error
from concurrent.futures import ThreadPoolExecutor
def send(i,tenant='corretora-b'):
 payload={'driver':{'document':str(90000000000+i),'birth_year':1985},'vehicle':{'plate':'PROBE'+str(i),'model':'Onix','year':2020,'value_cents':8000000},'coverage':'comprehensive'}
 req=u.Request('http://127.0.0.1:8080/quotes',data=json.dumps(payload).encode(),headers={'Content-Type':'application/json','X-Tenant-Id':tenant})
 try:
  with u.urlopen(req,timeout=12) as r: status=r.status;data=json.load(r)
 except urllib.error.HTTPError as e:status=e.code;data=json.load(e)
 return {'time':datetime.datetime.now().isoformat(),'status':status,'sources':[(x['partner'],x['source']) for x in data.get('quotes',[])],'missing':data.get('missing_partners')}
for i in range(4):
 time.sleep(16)
 result=send(i);print('probe',i,result,flush=True)
 # Repeat same risk while a successful quote is cached; no change to partners' profiles.
 print('repeat',i,send(i),flush=True)
