"""Fixture-only private protocol2 client; never a production parser substitute."""
import json,struct,subprocess
CHUNK=64*1024
class SyntaxWorker:
 def __init__(self,binary):self.process=subprocess.Popen([str(binary)],stdin=subprocess.PIPE,stdout=subprocess.PIPE,stderr=subprocess.DEVNULL,env={});self.identity=0
 def read(self,n):
  data=b''
  while len(data)<n:
   part=self.process.stdout.read(n-len(data))
   if not part:raise RuntimeError('private parser EOF')
   data+=part
  return data
 def frame(self):
  size=struct.unpack('>I',self.read(4))[0]
  if size>CHUNK:raise RuntimeError('oversize private frame')
  return self.read(size)
 def request(self,request):
  request=dict(request);self.identity+=1;request.update(protocol=2,id=self.identity);body=None
  if 'sql'in request:body=request.pop('sql').encode()
  if 'node'in request:body=json.dumps(request.pop('node'),ensure_ascii=False,separators=(',',':')).encode()
  if 'haystack'in request:body=request.pop('haystack').encode()
  control=json.dumps(request,ensure_ascii=False,separators=(',',':')).encode()
  if len(control)>CHUNK:raise RuntimeError('oversize control')
  self.process.stdin.write(struct.pack('>I',len(control))+control)
  if body is not None:
   for offset in range(0,len(body),CHUNK):chunk=body[offset:offset+CHUNK];self.process.stdin.write(struct.pack('>I',len(chunk))+chunk)
   self.process.stdin.write(b'\0\0\0\0')
  self.process.stdin.flush();header=json.loads(self.frame())
  if header.get('protocol')!=2 or header.get('id')!=self.identity or header.get('status')not in('result','error'):raise RuntimeError('invalid private response header')
  parts=[]
  while True:
   part=self.frame()
   if not part:break
   parts.append(part)
  return {header['status']:json.loads(b''.join(parts))}
 def close(self):
  if self.process.poll()is None:
   self.process.stdin.close()
   try:self.process.wait(timeout=5)
   except subprocess.TimeoutExpired:self.process.kill();self.process.wait();raise
  if self.process.returncode!=0:raise RuntimeError('parser fixture exit '+str(self.process.returncode))
