"""Coordinator-only generator: source 0.27.0 core, official grammar fixtures.
Build output exists only in a TemporaryDirectory; never links into the daemon.
Usage: python3 source_oracle.py SOURCE_CRATE_ROOT GO_MOD_CACHE [OUTPUT_JSON]
"""
import hashlib,json,pathlib,subprocess,sys,tempfile,tarfile
core=pathlib.Path(sys.argv[1]);mods=pathlib.Path(sys.argv[2])
archive=core.parent.parent.parent/'cache'/core.parent.name/'tree-sitter-0.27.0.crate'
expected='2038684e0058edba0d17302619f62eabce4a8e11c6ac59506996a8d79848851d'
if hashlib.sha256(archive.read_bytes()).hexdigest()!=expected:raise RuntimeError('source oracle archive checksum mismatch')
with tarfile.open(archive) as tar:
 for source in list((core/'src').rglob('*'))+list((core/'include').rglob('*'))+[core/'LICENSE']:
  if source.is_file():
   member=tar.extractfile(core.name+'/'+source.relative_to(core).as_posix())
   if member is None or member.read()!=source.read_bytes():raise RuntimeError('source oracle cached file mismatch: '+str(source))
fixtures=[
 ("rs","fn f() {}"), ("rs","fn broken() { let x = ; }\nfn intact() {}"),
 ("ts","interface Model {id: number}\nfunction use(x: Model) { return x.id; }"), ("ts","function broken( { return ;\nclass Intact {}"),
 ("tsx","function View() { return <div>Hello</div>; }"), ("tsx","function View( { return <div> }\nclass Intact {}"),
 ("js","class Model { run() { return 1; } }\nfunction use() { return new Model(); }"), ("js","function broken( { return ;\nclass Intact {}"),
 ("py","class Model:\n def run(self):\n  return 1\ndef use():\n return Model()\n"), ("py","def broken(:\n return (\nclass Intact:\n pass\n"),
 ("go","package main\ntype Model struct { ID int }\nfunc use() Model { return Model{} }"), ("go","package main\nfunc broken( { var x = ; }\ntype Intact struct {}"),
]
specs={"rs":("rust@v0.24.2","src","rust"),"ts":("typescript@v0.23.2","typescript/src","typescript"),"tsx":("typescript@v0.23.2","tsx/src","tsx"),"js":("javascript@v0.25.0","src","javascript"),"py":("python@v0.25.0","src","python"),"go":("go@v0.25.0","src","go")}
with tempfile.TemporaryDirectory(prefix="otto-repomap-oracle-") as tmp:
 tmp=pathlib.Path(tmp);c=tmp/"oracle.c";binary=tmp/"oracle"
 preamble='#include <tree_sitter/api.h>\n#include <stdio.h>\n#include <stdlib.h>\n#include <string.h>\n'
 for _,_,symbol in specs.values(): preamble+='extern const TSLanguage *tree_sitter_'+symbol+'(void);\n'
 body='int main(void) {\n'
 for ext,source in fixtures:
  symbol=specs[ext][2];literal=json.dumps(source,ensure_ascii=False)
  body+='{TSParser *p=ts_parser_new(); if(!ts_parser_set_language(p,tree_sitter_'+symbol+'())) return 2; const char *s='+literal+'; TSTree *t=ts_parser_parse_string(p,NULL,s,(uint32_t)strlen(s)); if(!t)return 3; char *v=ts_node_string(ts_tree_root_node(t));puts(v);free(v);ts_tree_delete(t);ts_parser_delete(p); }\n'
 c.write_text(preamble+body+'return 0;}\n')
 command=['cc','-std=c11','-D_DEFAULT_SOURCE','-D_DARWIN_C_SOURCE','-D_POSIX_C_SOURCE=200112L','-I'+str(core/'include'),'-I'+str(core/'src'),str(core/'src/lib.c'),str(c)]
 for module,rel,_ in specs.values():
  grammar=mods/('github.com/tree-sitter/tree-sitter-'+module)/rel
  command+=['-I'+str(grammar),str(grammar/'parser.c')]
  if (grammar/'scanner.c').exists():command+=[str(grammar/'scanner.c')]
 command+=['-o',str(binary)]
 subprocess.run(command,check=True)
 asts=subprocess.check_output([str(binary)],text=True).splitlines()
 if len(asts)!=len(fixtures):raise RuntimeError('oracle output count')
 result={'source_core':'0.27.0','source_core_archive_sha256':'2038684e0058edba0d17302619f62eabce4a8e11c6ac59506996a8d79848851d','fixtures':[{'ext':e,'source':s,'sexp':a}for(e,s),a in zip(fixtures,asts)]}
 output=pathlib.Path(sys.argv[3]) if len(sys.argv)>3 else pathlib.Path(__file__).with_name('source-core-0.27.0.json')
 output.write_text(json.dumps(result,indent=2)+'\n')
 print('Wrote',len(asts),'source-core AST goldens to',output)
