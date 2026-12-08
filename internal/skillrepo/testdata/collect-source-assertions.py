import json,re,hashlib
from pathlib import Path
root=Path('.reference/1f2ef5417569cd885d4768c34f10deca770c4b6d')
p=Path('internal/skillrepo/testdata/source-cases.json');v=json.loads(p.read_text())
def skip(s,i):
 if s.startswith('//',i):
  j=s.find('\n',i+2);return len(s) if j<0 else j
 if s.startswith('/*',i):
  depth=1;j=i+2
  while j<len(s) and depth:
   if s.startswith('/*',j):depth+=1;j+=2
   elif s.startswith('*/',j):depth-=1;j+=2
   else:j+=1
  return j
 raw=re.match(r'(?:b)?r(#{0,16})"',s[i:])
 if raw:
  end='"'+raw[1];j=s.find(end,i+len(raw[0]));return len(s) if j<0 else j+len(end)
 if s[i]=='"':
  j=i+1
  while j<len(s):
   if s[j]=='\\':j+=2
   elif s[j]=='"':return j+1
   else:j+=1
  return len(s)
 if s[i]=="'":
  char=re.match(r"'(?:[^'\\\n]|\\(?:u\{[0-9a-fA-F_]+\}|x[0-9a-fA-F]{2}|.))'",s[i:])
  if char:return i+len(char[0])
 return i

def balanced(s,i):
 op=s[i];cl={'(':')','[':']','{':'}'}[op];n=1;j=i+1
 while j<len(s):
  k=skip(s,j)
  if k>j:j=k;continue
  if s[j]==op:n+=1
  if s[j]==cl:
   n-=1
   if n==0:return j+1
  j+=1
 raise RuntimeError('unbalanced')
count=0
for f in v['files']:
 s=(root/f['source']).read_text();assert hashlib.sha256(s.encode()).hexdigest()==f['sha256'],f['source']
 for c in f['cases']:
  match=re.search(r'\bfn\s+'+re.escape(c['name'])+r'\s*\(',s)
  if not match:raise RuntimeError(c['name'])
  a=s.find('{',match.end());b=balanced(s,a);body=s[match.start():b];c['source_case_sha256']=hashlib.sha256(body.encode()).hexdigest()
  out=[];i=a+1
  while i<b:
   j=skip(s,i)
   if j>i:i=j;continue
   m=re.match(r'assert(?:_eq|_ne)?!\s*([\(\[\{])',s[i:])
   if m:
    op=i+len(m[0])-1;end=balanced(s,op);expr=s[i:end];out.append({'line':s.count('\n',0,i)+1,'end_line':s.count('\n',0,end)+1,'expression':expr,'sha256':hashlib.sha256(expr.encode()).hexdigest()});i=end
   else:i+=1
  c['source_assertions']=out;count+=len(out)
# Helpers called from original tests are tracked separately from named cases.
# Count each lexical assertion site once, rather than multiplying by calls.
helper_count=0
for f in v['files']:
 s=(root/f['source']).read_text()
 if not f['source'].endswith('/skill_eval_recovery_tests.rs'):continue
 match=re.search(r'\bfn\s+assert_commands\s*\(',s)
 a=s.find('{',match.end());b=balanced(s,a);out=[];i=a+1
 while i<b:
  j=skip(s,i)
  if j>i:i=j;continue
  m=re.match(r'assert(?:_eq|_ne)?!\s*([\(\[\{])',s[i:])
  if m:
   end=balanced(s,i+len(m[0])-1);expr=s[i:end]
   out.append({'line':s.count('\n',0,i)+1,'end_line':s.count('\n',0,end)+1,'expression':expr,'sha256':hashlib.sha256(expr.encode()).hexdigest()});i=end
  else:i+=1
 calls=[]
 for c in f['cases']:
  m=re.search(r'\bfn\s+'+re.escape(c['name'])+r'\s*\(',s);start=s.find('{',m.end());end=balanced(s,start)
  if re.search(r'\bassert_commands\s*\(',s[start:end]):calls.append(c['name'])
 f['helpers']=[{'name':'assert_commands','line':s.count('\n',0,match.start())+1,'source_helper_sha256':hashlib.sha256(s[match.start():b].encode()).hexdigest(),'source_assertions':out,'called_by':calls,'go_helper':'internal/skilleval/rating_recovery_test.go:assertRatingCommands','scope':'Six source predicates preserved in one real-score helper; named groups still retain individual mapping statuses.'}]
 helper_count+=len(out)
v['source_helper_assertion_macro_sites']=helper_count
v['source_named_plus_helper_assertion_macro_sites']=count+helper_count
v['source_assertion_macro_sites']=count;v['source_case_count']=sum(len(f['cases']) for f in v['files']);p.write_text(json.dumps(v,indent=2,ensure_ascii=False)+'\n');print(v['source_case_count'],count)
