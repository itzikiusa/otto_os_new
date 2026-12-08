"""Run only the existing private syntax binary over caller-provided fixtures.
Also capture actual PG/MySQL parses of every function-argument string value.
No server, credentials, user profile or code execution other than the parser.
"""
import json,pathlib,sys
from wire import SyntaxWorker
binary=pathlib.Path(sys.argv[1]).resolve();requests=json.loads(pathlib.Path(sys.argv[2]).read_text());output=pathlib.Path(sys.argv[3]);worker=SyntaxWorker(binary)
queue=[(r['dialect'],r['sql']) for r in requests];seen=set();results=[]
try:
 for dialect,sql in queue:
  if (dialect,sql) in seen:continue
  seen.add((dialect,sql));response=worker.request({'op':'parse','dialect':dialect,'sql':sql});row={'dialect':dialect,'sql':sql,**response};results.append(row)
  for event in row.get('result',{}).get('visit',[]):
   for arg in (event.get('payload')or{}).get('argument_values',[]):
    value=arg['value']
    if not isinstance(value,dict):continue
    for kind,text in value.items():
     if kind=='DollarQuotedString':text=text['value']
     elif kind not in ('SingleQuotedString','DoubleQuotedString','EscapedStringLiteral','NationalStringLiteral','TripleSingleQuotedString','TripleDoubleQuotedString'):continue
     queue.extend((dialect,text)for dialect in ('postgres','mysql'))
 worker.close()
 output.parent.mkdir(parents=True,exist_ok=True);output.write_text(json.dumps({'parser_version':'0.63.0','source':'source_requests.json plus actual argument literal reparses','cases':results},indent=2)+'\n');print('Wrote',len(results),'actual parser fixtures,',output.stat().st_size,'bytes to',output)
finally:
 if worker.process.poll()is None:worker.process.kill();worker.process.wait()
