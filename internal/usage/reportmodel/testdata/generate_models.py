#!/usr/bin/env python3
"""Generate explicit typed DTO code from the pinned read-only source, not CRUD."""
from pathlib import Path
import re,hashlib
base=Path(__file__).resolve().parents[1]
source=Path('/Users/otto-dev/claude_ade/crates/otto-usage/src/types.rs')
assert hashlib.sha256(source.read_bytes()).hexdigest()=='245f69926909d214bcf6f84406eda0daad2b1fd4d23bddf90aed8dc9dc70acd1'
text=source.read_text()
exclude={'UsageEvent','UsageConfig','MetricPoint','TokenTotals','DailyModelUsage','CcusageCheckReq','CcusageDiffRow','CcusageDayRow','CcusageCheck'}
aliases={'TokenTotals','DailyModelUsage'}
models={}
for match in re.finditer(r'pub struct (\w+) \{(.*?)^}',text,re.M|re.S):
 name,body=match.groups()
 if name in exclude and name not in aliases:continue
 fields=[];attrs=[]
 for line in body.splitlines():
  if '#[serde(' in line:attrs.append(line.strip())
  m=re.search(r'pub (\w+): ([\w<>]+),',line)
  if m:
   key,ty=m.groups();attribute=' '.join(attrs);attrs=[]
   fields.append({'key':key,'ty':ty,'default':'default' in attribute,'skip':'skip_serializing' in attribute,'omit':'skip_serializing_if' in attribute,'alias':re.findall(r'alias = "([^"]+)"',attribute),'default_all':'scope_all' in attribute})
 models[name]=fields
models['DayModelRow']=[dict(f,default=False,skip=False,omit=False,alias=[],default_all=False) for f in models['DailyModelUsage'][:3]]+[
 {'key':key,'ty':ty,'default':False,'skip':False,'omit':False,'alias':[],'default_all':False} for key,ty in [('events','u64'),('input_tokens','u64'),('output_tokens','u64'),('cache_read_tokens','u64'),('cache_write_tokens','u64'),('total_tokens','u64'),('cost_usd','f64')]]
acronyms={'id':'ID','usd':'USD','ms':'MS','pr':'PR'}
def go_name(s):return ''.join(acronyms.get(x,x.title()) for x in s.split('_'))
def go_type(t):
 if t.startswith('Option<'):return '*'+go_type(t[7:-1])
 if t.startswith('Vec<'):return '[]'+go_type(t[4:-1])
 return {'String':'string','u64':'uint64','u32':'uint32','f64':'float64','bool':'bool'}.get(t,t)
def schema_name(name):return name[0].lower()+name[1:]+'Schema'
enums={'AttributionDimension':['repo','branch','pr','story','swarm_task','workflow','channel','review','origin'],'TailerState':['running','retrying','stopped']}
def descriptor(t):
 if t.startswith('Option<'):return descriptor(t[7:-1])+',Nullable:true'
 if t.startswith('Vec<'):return 'Kind:serdejson.Array,Element:&serdejson.Field{'+descriptor(t[4:-1])+'}'
 if t in enums:return 'Kind:serdejson.Enum,Variants:[]string{'+','.join('"'+x+'"' for x in enums[t])+'}'
 if t in models:return 'Kind:serdejson.Struct,Schema:schemaPointer('+schema_name(t)+'())'
 return 'Kind:serdejson.'+{'String':'String','u64':'Uint64','u32':'Uint32','f64':'Float64','bool':'Bool'}[t]
code=['// Code generated from pinned otto-usage/src/types.rs by testdata/generate_models.py; DO NOT EDIT.','package reportmodel','import("encoding/json";"otto/internal/serdejson";"otto/internal/usage/ccusage")','type TokenTotals = ccusage.TokenTotals','type DailyModelUsage = ccusage.DailyModelUsage','type sourceFloat float64','func(f sourceFloat)MarshalJSON()([]byte,error){return serdejson.MarshalFloat64(float64(f)),nil}']
for name,fields in models.items():
 if name not in aliases:
  code.append('type '+name+' struct {')
  for f in fields:code.append(go_name(f['key'])+' '+go_type(f['ty'])+' `json:"'+f['key']+'"`')
  code.append('}')
 code.append('func '+schema_name(name)+'() serdejson.Schema {return serdejson.Schema{Name:"'+name+'",Fields:[]serdejson.Field{')
 for f in fields:
  optional=f['ty'].startswith('Option<')
  extras=(',Default:true' if f['default'] else '')+(',Required:true' if not optional and not f['default'] else '')
  if f['alias']:extras+=',Aliases:[]string{'+','.join('"'+a+'"' for a in f['alias'])+'}'
  code.append('{Name:"'+f['key']+'",'+descriptor(f['ty'])+extras+'},')
 code.append('}}}')
 code.append('func decode'+name+'(value any)('+name+',error){out:='+name+'{}')
 for f in fields:
  if f['default_all']:code.append('out.'+go_name(f['key'])+'="all"')
  if f['ty'].startswith('Vec<'):code.append('out.'+go_name(f['key'])+'='+go_type(f['ty'])+'{}')
 code.append('fields,err:=valueStruct(value,'+schema_name(name)+'());if err!=nil{return out,err}')
 def assign(t,expr,target,indent=''):
  if t.startswith('Option<'):
   return ['if '+expr+'!=nil{']+assign(t[7:-1],expr,'parsed')+[''+target+'=&parsed','}']
  if t.startswith('Vec<'):
   return [target+'='+go_type(t)+'{}','for _,element:=range '+expr+'.([]any){']+assign(t[4:-1],'element','parsed')+[target+'=append('+target+',parsed)','}']
  if t in models:return [target+',err:=decode'+t+'('+expr+');if err!=nil{return out,err}']
  if t in enums:return [target+':='+t+'('+expr+'.(string))']
  return [target+':='+expr+'.('+go_type(t)+')']
 for f in fields:
  field=go_name(f['key']);t=f['ty'];code.append('if value,exists:=fields["'+f['key']+'"];exists{')
  if t.startswith('Option<'):
   inner=t[7:-1];code.append('if value!=nil{')
   code+=assign(inner,'value','parsed');code.append('out.'+field+'=&parsed');code.append('}')
  elif t.startswith('Vec<'):
   code.append('for _,element:=range value.([]any){');code+=assign(t[4:-1],'element','parsed');code.append('out.'+field+'=append(out.'+field+',parsed)');code.append('}')
  elif t in models:
   code.append('parsed,err:=decode'+t+'(value);if err!=nil{return out,err};out.'+field+'=parsed')
  elif t in enums:code.append('out.'+field+'='+t+'(value.(string))')
  else:code.append('out.'+field+'=value.('+go_type(t)+')')
  code.append('}')
 code.append('return out,nil}')
 if name in aliases:continue
 code.append('func(out *'+name+')UnmarshalJSON(raw []byte)error{value,err:=rawStruct(raw,'+schema_name(name)+'());if err!=nil{return err};parsed,err:=decode'+name+'(value);if err==nil{*out=parsed};return err}')
 if name=='DayModelRow':continue
 code.append('func(out '+name+')MarshalJSON()([]byte,error){')
 for f in fields:
  if f['ty'].startswith('Vec<'):code.append('if out.'+go_name(f['key'])+'==nil{out.'+go_name(f['key'])+'='+go_type(f['ty'])+'{}}')
 code.append('return json.Marshal(struct{')
 serialized=[f for f in fields if not f['skip'] or f['omit']]
 for f in serialized:
  ty='sourceFloat' if f['ty']=='f64' else go_type(f['ty'])
  code.append(go_name(f['key'])+' '+ty+' `json:"'+f['key']+(',omitempty' if f['omit'] else '')+'"`')
 code.append('}{')
 for f in serialized:
  val='out.'+go_name(f['key'])
  if f['ty']=='f64':val='sourceFloat('+val+')'
  code.append(val+',')
 code.append('})}')
code.append('func decodeKnown[T any](value any)(T,error){var out T;switch ptr:=any(&out).(type){')
for name in models:code.append('case *'+name+':v,err:=decode'+name+'(value);if err!=nil{return out,err};*ptr=v')
code.append('default:return out,unsupportedDestination(out)};return out,nil}')
code.append('func decodeRawKnown[T any](raw []byte)(T,error){var out T;switch ptr:=any(&out).(type){')
for name in models:code.append('case *'+name+':fields,err:=rawStruct(raw,'+schema_name(name)+'());if err!=nil{return out,err};v,err:=decode'+name+'(fields);if err!=nil{return out,err};*ptr=v')
code.append('default:return out,unsupportedDestination(out)};return out,nil}')
(base/'types_generated.go').write_text('\n'.join(code)+'\n')
