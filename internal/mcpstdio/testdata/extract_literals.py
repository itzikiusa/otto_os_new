"""Translate only finite source json! literals; never compile/evaluate Rust.

Unknown identifiers/expressions fail. This is fixture generation, not an app
parser or a Rust oracle. Original byte ranges+whole hashes make review repeatable.
"""
from pathlib import Path
import hashlib,json,re,sys

PACKAGE=Path(__file__).resolve().parent.parent
ROOT=PACKAGE.parent.parent
SOURCE=ROOT/'.reference/1f2ef5417569cd885d4768c34f10deca770c4b6d'
JSON=json.JSONDecoder()

def sha(raw):return hashlib.sha256(raw).hexdigest()
class Literal:
 def __init__(self,text,constants):self.text=text;self.at=0;self.constants=constants
 def space(self):
  while True:
   rest=self.text[self.at:]
   match=re.match(r'\s+|//[^\n]*(?:\n|$)|/\*.*?\*/',rest,re.S)
   if not match:return
   self.at+=len(match.group())
 def token(self):
  self.space();start=self.at;c=self.text[self.at]
  if c=='"':
   value,end=JSON.raw_decode(self.text,self.at);self.at=end;return value
  if c in '{[':
   self.at+=1;end='}' if c=='{' else ']';result={} if c=='{' else []
   while True:
    self.space()
    if self.text[self.at]==end:self.at+=1;return result
    if c=='{':
     key=self.token();assert isinstance(key,str);self.space();assert self.text[self.at]==':';self.at+=1
     value=self.token();assert key not in result,'unexpected duplicate source literal key';result[key]=value
    else:result.append(self.token())
    self.space()
    if self.text[self.at]==end:self.at+=1;return result
    assert self.text[self.at]==',',self.text[self.at:self.at+40];self.at+=1
  name=re.match(r'[A-Za-z_][A-Za-z_0-9]*',self.text[self.at:])
  if name:
   self.at+=len(name.group());name=name.group()
   if name in ('true','false','null'):return {'true':True,'false':False,'null':None}[name]
   if name in self.constants:return self.constants[name]
   raise ValueError('unsupported source expression '+name)
  value,end=JSON.raw_decode(self.text,self.at);assert isinstance(value,(int,float));self.at=end;return value

def extract(path,function,all_macros=False):
 raw=path.read_bytes();text=raw.decode();start=text.index('fn '+function+'(');end=text.index('\n}',start)+2
 body=text[start:end];constants={}
 for key in ('REPO_REF_DESC','WS_DIR_DESC'):
  match=re.search(r'const '+key+r':[^=]*=\s*("(?:[^"\\]|\\.)*")\s*;',text)
  if match:constants[key]=json.loads(match.group(1))
 results=[];records=[];cursor=0
 while True:
  match=re.search(r'json!\s*\(',body[cursor:])
  if not match:break
  macro=cursor+match.start();literal_start=cursor+match.end();reader=Literal(body[literal_start:],constants);value=reader.token();reader.space()
  assert reader.text[reader.at]==')','literal must end at macro close'
  macro_end=literal_start+reader.at+1
  begin_byte=len(text[:start+macro].encode());end_byte=len(text[:start+macro_end].encode())
  records.append({'file':str(path.relative_to(SOURCE)),'source_sha256':sha(raw),'byte_start':begin_byte,'byte_end_exclusive':end_byte,'line_start':text.count('\n',0,start+macro)+1,'line_end':text.count('\n',0,start+macro_end)+1,'slice_sha256':sha(raw[begin_byte:end_byte])})
  results.append(value);cursor=macro_end
  if not all_macros:break
 assert results,'no source literal'
 return (results if all_macros else results[0]),records


def twin_metadata(path):
 raw=path.read_bytes();text=raw.decode();start=text.index('pub(super) const NATIVE_TWINS:');start=text.index('= &[',start)+4;end=text.index('\n];',start)
 body=text[start:end];entries=[];pos=0
 constants={}
 for key in ('REPO_REF_DESC','WS_DIR_DESC'):
  match=re.search(r'const '+key+r':[^=]*=\s*("(?:[^"\\]|\\.)*")\s*;',text)
  if match:constants[key]=json.loads(match.group(1))
 scoped_constants={'WS_DIR_ARG': [('workspace_id',constants['WS_DIR_DESC'])], 'SESSION_ARG':[('session_id',None)], 'WS_OPT_ARG':[('workspace_id','Optional workspace id or name.')]}
 while pos<len(body):
  whitespace=Literal(body[pos:],constants);whitespace.space();pos+=whitespace.at
  if pos==len(body):break
  entry_start=pos;depth=0;in_string=False;escape=False
  while pos<len(body):
   c=body[pos]
   if in_string:
    if escape:escape=False
    elif c=='\\':escape=True
    elif c=='"':in_string=False
   elif c=='"':in_string=True
   elif c in '([{':depth+=1
   elif c in ')]}':depth-=1
   elif c==',' and depth==0:break
   pos+=1
  entry=body[entry_start:pos].strip();pos+=1
  def string_at(at):return JSON.raw_decode(entry,at)
  if entry.startswith('twin('):
   match=re.fullmatch(r'twin\("([^"\\]+)"\)',entry);assert match,entry
   entries.append({'short':match.group(1),'scoped':[],'note':None});continue
  if entry.startswith('NativeTwin'):
   short=re.search(r'short:\s*("(?:[^"\\]|\\.)*")',entry);scoped=re.search(r'scoped:\s*([A-Z_]+)',entry);note=re.search(r'note:\s*Some\(\s*("(?:[^"\\]|\\.)*")\s*,?\s*\)',entry)
   assert short and scoped and note,entry
   entries.append({'short':json.loads(short.group(1)),'scoped':scoped_constants[scoped.group(1)],'note':json.loads(note.group(1))});continue
  assert entry.startswith('scoped_twin('),entry
  match=re.match(r'scoped_twin\(\s*("(?:[^"\\]|\\.)*")\s*,\s*',entry);assert match,entry
  short=json.loads(match.group(1));rest=entry[match.end():].strip();symbol=re.fullmatch(r'([A-Z_]+)\s*,?\s*\)',rest)
  if symbol:scoped=scoped_constants[symbol.group(1)]
  else:
   pair=re.fullmatch(r'&\[\s*\(\s*("(?:[^"\\]|\\.)*")\s*,\s*(None|Some\(\s*"(?:[^"\\]|\\.)*"\s*\))\s*,?\s*\)\s*,?\s*\]\s*,?\s*\)',rest)
   assert pair,rest
   key=json.loads(pair.group(1));note=pair.group(2);desc=None if note=='None' else json.loads(re.search(r'Some\(\s*("(?:[^"\\]|\\.)*")',note).group(1));scoped=[(key,desc)]
  entries.append({'short':short,'scoped':scoped,'note':None})
 begin_byte=len(text[:start].encode());end_byte=len(text[:end].encode())
 record={'file':str(path.relative_to(SOURCE)),'source_sha256':sha(raw),'byte_start':begin_byte,'byte_end_exclusive':end_byte,'line_start':text.count('\n',0,start)+1,'line_end':text.count('\n',0,end)+1,'slice_sha256':sha(raw[begin_byte:end_byte])}
 return entries,[record]

base_path=SOURCE/'crates/ottod/src/mcp_tools/catalog.rs'
base,records=extract(base_path,'base_tool_catalog')
console,extra=extract(base_path,'console_tool_catalog');records+=extra
assistant,extra=extract(SOURCE/'crates/ottod/src/mcp_tools/assistant.rs','assistant_tool_specs',True);records+=extra
twins,extra=twin_metadata(base_path);records+=extra
value={'base':base['tools'],'console':console,'assistant':assistant,'twins':twins}
output=(json.dumps(value,ensure_ascii=False,separators=(',',':'))+'\n').encode()
provenance={'kind':'source-literal translation, not executed Rust oracle','source_revision':'1f2ef5417569cd885d4768c34f10deca770c4b6d','output_sha256':sha(output),'extractions':records,'counts':{key:len(items) for key,items in value.items()}}
files={PACKAGE/'catalog_literals.json':output,PACKAGE/'testdata/catalog-literals-provenance.json':(json.dumps(provenance,indent=2)+'\n').encode()}
for path,raw in files.items():
 if '--check' in sys.argv:assert path.read_bytes()==raw,str(path)+' differs'
 else:path.write_bytes(raw)
print(json.dumps(provenance['counts']))
