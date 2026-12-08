"""Synthetic bounded parser expansion probe; no SQL server or user data.
Existing binary only. Response is streamed to owned temporary files, not RAM.
Stops a case at 512 MiB sampled worker RSS or 30 seconds; retains small metrics.
"""
import json,os,pathlib,re,signal,subprocess,tempfile,time,struct,sys
binary=pathlib.Path(sys.argv[1]).resolve();results=[]
maximum=2*1024*1024
cases=[('import-literal-3MiB',"INSERT INTO imported(data) VALUES ('"+'x'*(3*1024*1024)+"')"),('literal-2MiB',"SELECT '"+'x'*(maximum-9)+"'"),('unicode-2MiB',"SELECT '"+'é'*((maximum-9)//2)+"'")]
for length in [16*1024,64*1024,256*1024,1024*1024,maximum]:cases.append(('projection-'+str(length),'SELECT '+','.join('1' for _ in range((length-7+1)//2))))
for name,sql in cases:
 control=json.dumps({'protocol':2,'id':1,'op':'parse','dialect':'generic'}).encode();payload=sql.encode()
 with tempfile.TemporaryDirectory(prefix='otto-sql-expansion-') as folder:
  folder=pathlib.Path(folder);output=folder/'response';stats=folder/'stats';start=time.monotonic();sampled=0;stopped=None
  with output.open('wb') as out,stats.open('wb') as err:
   process=subprocess.Popen(['/usr/bin/time','-l',str(binary)],stdin=subprocess.PIPE,stdout=out,stderr=err,start_new_session=True,env={})
   process.stdin.write(struct.pack('>I',len(control))+control)
   for offset in range(0,len(payload),64*1024):
    chunk=payload[offset:offset+64*1024];process.stdin.write(struct.pack('>I',len(chunk))+chunk)
   process.stdin.write(b'\0\0\0\0');process.stdin.close()
   while process.poll() is None:
    rows=subprocess.check_output(['/bin/ps','-axo','pid=,ppid=,rss='],text=True)
    processes=[tuple(map(int,row.split()))for row in rows.splitlines()if len(row.split())==3]
    owned={process.pid};changed=True
    while changed:
     new={pid for pid,ppid,rss in processes if ppid in owned};changed=not new.issubset(owned);owned|=new
    rss=sum(rss*1024 for pid,ppid,rss in processes if pid in owned);sampled=max(sampled,rss)
    if rss>512*1024*1024:stopped='sampled RSS exceeded 512 MiB'
    if time.monotonic()-start>30:stopped='30 second timeout'
    if stopped:os.killpg(process.pid,signal.SIGTERM);break
    time.sleep(.1)
   code=process.wait()
  stat=stats.read_text();match=re.search(r'(\d+)\s+maximum resident set size',stat)
  row={'case':name,'sql_bytes':len(sql.encode()),'elapsed_seconds':time.monotonic()-start,'exit_code':code,'response_wire_bytes':output.stat().st_size,'sampled_owned_rss_bytes':sampled,'time_max_rss_bytes':int(match[1])if match else None,'stopped':stopped}
  if output.stat().st_size>4:
   with output.open('rb') as inp:
    length=struct.unpack('>I',inp.read(4))[0];header=inp.read(length);bodybytes=0;frames=0;largest=0;complete=False
    while True:
     size=inp.read(4)
     if len(size)!=4:break
     size=struct.unpack('>I',size)[0]
     if size==0:complete=True;break
     if size>64*1024:raise RuntimeError('response oversize chunk')
     chunk=inp.read(size);bodybytes+=len(chunk);frames+=1;largest=max(largest,size)
     if len(chunk)!=size:break
    row.update(response_body_bytes=bodybytes,response_frames=frames,largest_chunk=largest,complete=complete)

  results.append(row);print(json.dumps(row),flush=True)
pathlib.Path(__file__).with_name(sys.argv[2] if len(sys.argv)>2 else 'expansion-first.json').write_text(json.dumps({'binary':str(binary),'cases':results},indent=2)+'\n')
