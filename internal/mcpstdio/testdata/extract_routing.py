"""Project finite Rust constant arrays to fixture metadata, with byte provenance.
No Rust evaluation/build. Unknown tokens/expressions fail rather than emit stubs.
"""
from pathlib import Path
import hashlib,json,re,sys
ROOT=Path(__file__).resolve().parents[3]
PACKAGE=ROOT/'internal/mcpstdio'
SOURCE=ROOT/'.reference/1f2ef5417569cd885d4768c34f10deca770c4b6d'
BASE=SOURCE/'crates/ottod/src/mcp_tools'
class Array:
 def __init__(self,text):self.text=text;self.at=0
 def space(self):
  while True:
   match=re.match(r'\s+|//[^\n]*(?:\n|$)|/\*.*?\*/',self.text[self.at:],re.S)
   if not match:return
   self.at+=len(match.group())
 def parse(self):
  self.space();c=self.text[self.at]
  if c=='&':self.at+=1;return self.parse()
  if c=='"':value,self.at=json.JSONDecoder().raw_decode(self.text,self.at);return value
  if c in '[(':
   end=']' if c=='[' else ')';self.at+=1;out=[]
   while True:
    self.space()
    if self.text[self.at]==end:self.at+=1;return out
    out.append(self.parse());self.space()
    if self.text[self.at]==end:self.at+=1;return out
    assert self.text[self.at]==',';self.at+=1
  match=re.match(r'Twin(?:Scope|Reply)::([A-Za-z]+)',self.text[self.at:]);assert match,self.text[self.at:self.at+60]
  self.at+=len(match.group());kind=match.group(1);self.space()
  if self.text[self.at]=='(':args=self.parse();assert len(args)==1;return {'kind':kind,'key':args[0]}
  return kind
sha=lambda b:hashlib.sha256(b).hexdigest()
value={};records=[]
for file,name,key in [
 ('native_refs.rs','NATIVE_DIRECTORY_TOOLS','directories'),('native_refs.rs','NATIVE_REF_ARGS','refs'),('native_refs.rs','NATIVE_REPO_REF_TOOLS','repo_tools'),
 ('dispatch.rs','FEATURE_READ_TOOLS','feature_reads'),('dispatch.rs','ROUTED_TWINS','routed_twins'),
 ('catalog.rs','NARROW_SOURCES','narrow_sources'),('catalog.rs','NARROW_HIDDEN_PREFIXES','narrow_hidden_prefixes'),('catalog.rs','GOVERNED_ALIASED_BY_NATIVE','aliases'),
 ('assistant.rs','ASSISTANT_TOOLS','assistant_routes'),
]:
 path=BASE/file;raw=path.read_bytes();text=raw.decode();start=text.index('const '+name+':');start=text.index('=',start)+1
 parser=Array(text[start:]);value[key]=parser.parse();finish=start+parser.at
 begin=len(text[:start].encode());end=len(text[:finish].encode())
 records.append({'name':name,'file':str(path.relative_to(SOURCE)),'source_sha256':sha(raw),'byte_start':begin,'byte_end_exclusive':end,'line_start':text.count('\n',0,start)+1,'line_end':text.count('\n',0,finish)+1,'slice_sha256':sha(raw[begin:end])})
output=(json.dumps(value,ensure_ascii=False,separators=(',',':'))+'\n').encode()
provenance={'kind':'source constant translation, not executed Rust oracle','source_revision':'1f2ef5417569cd885d4768c34f10deca770c4b6d','output_sha256':sha(output),'extractions':records,'counts':{k:len(v) for k,v in value.items()}}
for path,raw in {PACKAGE/'routing_metadata.json':output,PACKAGE/'testdata/routing-metadata-provenance.json':(json.dumps(provenance,indent=2)+'\n').encode()}.items():
 if '--check' in sys.argv:assert path.read_bytes()==raw,str(path)+' differs'
 else:path.write_bytes(raw)
print(json.dumps(provenance['counts']))
