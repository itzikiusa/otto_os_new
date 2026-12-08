#!/usr/bin/env python3
"""Read-only extraction of pinned agent-run source tests and assertion macros."""
import hashlib,json,re,sys
from pathlib import Path

def skip_literal(s,i):
    if s.startswith('//',i):
        p=s.find('\n',i+2);return len(s) if p<0 else p
    if s.startswith('/*',i):
        depth=1;p=i+2
        while p<len(s) and depth:
            if s.startswith('/*',p):depth+=1;p+=2
            elif s.startswith('*/',p):depth-=1;p+=2
            else:p+=1
        return p
    raw=re.match(r'(?:b?r)(#*)"',s[i:])
    if raw:
        end='"'+raw.group(1);p=s.find(end,i+raw.end());return len(s) if p<0 else p+len(end)
    if s[i]=='"' or s.startswith('b"',i):
        p=i+(2 if s.startswith('b"',i) else 1)
        while p<len(s):
            if s[p]=='\\':p+=2
            elif s[p]=='"':return p+1
            else:p+=1
        return p
    if s[i]=="'":
        # Rust character literals, excluding lifetimes.
        char=re.match(r"'(?:\\(?:u\{[0-9a-fA-F_]+\}|x[0-9a-fA-F]{2}|.)|[^'\\])'",s[i:],re.S)
        if char:return i+char.end()
    return i

def balanced(s,start):
    closers={'(':')','[':']','{':'}'};stack=[closers[s[start]]];p=start+1
    while p<len(s):
        skipped=skip_literal(s,p)
        if skipped!=p:p=skipped;continue
        c=s[p]
        if c in closers:stack.append(closers[c])
        elif c==stack[-1]:
            stack.pop()
            if not stack:return p+1
        p+=1
    raise ValueError('unclosed source at '+str(start))

def extract(root,inventory):
    tests=[]
    for f in inventory['files']:
        path=root/f['path'];raw=path.read_bytes()
        if hashlib.sha256(raw).hexdigest()!=f['sha256']:raise ValueError('source drift '+str(path))
        s=raw.decode()
        for m in re.finditer(r'#\[(?:tokio::)?test\]\s*(?:async\s+)?fn\s+(\w+)\s*\([^)]*\)\s*\{',s):
            start=m.end()-1;end=balanced(s,start);body=s[start:end];assertions=[]
            for a in re.finditer(r'\b(assert(?:_eq|_ne)?|debug_assert(?:_eq|_ne)?)!\s*\(',body):
                off=start+a.start();opening=start+a.end()-1;finish=balanced(s,opening)
                assertions.append({'source_ref':f['path']+':'+str(s.count('\n',0,off)+1),'macro':a.group(1),'expression':s[off:finish],'source_sha256':hashlib.sha256(s[off:finish].encode()).hexdigest(),'go_assertion_refs':[],'status':'missing','missing_case':True,'rationale':''})
            tests.append({'source_file':f['path'],'source_test':m.group(1),'source_line':s.count('\n',0,m.start())+1,'assertions':assertions})
    found={a['source_ref'] for t in tests for a in t['assertions']}
    helpers=[]
    for f in inventory['files']:
        s=(root/f['path']).read_text()
        for a in re.finditer(r'\b(assert(?:_eq|_ne)?|debug_assert(?:_eq|_ne)?)!\s*\(',s):
            ref=f['path']+':'+str(s.count('\n',0,a.start())+1)
            if ref in found:continue
            finish=balanced(s,a.end()-1);expression=s[a.start():finish]
            helpers.append({'source_ref':ref,'macro':a.group(1),'expression':expression,'source_sha256':hashlib.sha256(expression.encode()).hexdigest(),'go_assertion_refs':[],'status':'missing','missing_case':True,'rationale':''})
    return {'schema_version':1,'source_revision':inventory['source_revision'],'tests':tests,'helper_assertions':helpers,'totals':{'source_tests':len(tests),'source_assertions':sum(len(t['assertions']) for t in tests)+len(helpers)},'review_status':'authoring; no ledger certification'}
if __name__=='__main__':
    here=Path(__file__).resolve().parent
    inventory=json.loads((here/'source-inventory.json').read_text())
    source=Path(sys.argv[1]) if len(sys.argv)>1 else Path('/Users/otto-dev/claude_ade')
    data=extract(source,inventory)
    target=here/'source-assertion-map.json'
    if target.exists():
        previous=json.loads(target.read_text());old={a['source_ref']:a for t in previous['tests'] for a in t['assertions']};old.update({a['source_ref']:a for a in previous.get('helper_assertions',[])})
        for t in data['tests']:
            for a in t['assertions']:
                if a['source_ref'] in old and old[a['source_ref']]['source_sha256']==a['source_sha256']:
                    for key in ['go_assertion_refs','status','missing_case','rationale']:a[key]=old[a['source_ref']].get(key,a[key])
    target.write_text(json.dumps(data,indent=2)+'\n')
    print(json.dumps(data['totals']))
