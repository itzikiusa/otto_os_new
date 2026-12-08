#!/usr/bin/env python3
"""Synthetic MultiRun wire requests only; no app/profile/DB access."""
import json

BASE = '"statement":"SELECT :x","targets":[{"connection_id":"synthetic"}]'
CASES = [
    ('minimal', '{'+BASE+'}'),
    ('empty-object', '{}'), ('root-null', 'null'), ('root-string', '"start"'),
    ('root-array-empty', '[]'), ('root-array-spec-short', '["SELECT",[]]'),
    ('root-array-spec-full', '["SELECT",[],[],null,null,null,false]'),
    ('root-array-start-full', '["SELECT",[],[],null,null,null,false,null,true,false,null]'),
    ('missing-statement', '{"targets":[]}'), ('missing-targets', '{"statement":"SELECT"}'),
    ('wrong-case', '{"Statement":"SELECT","Targets":[]}'),
    ('all-default-nulls', '{'+BASE+',"max_rows":null,"timeout_ms":null,"mask":null,"concurrency":null,"plan_hash":null}'),
    ('all-explicit', '{'+BASE+',"params":[{"name":"x","values":["1"],"type":"number"}],"max_rows":0,"timeout_ms":18446744073709551615,"mask":true,"read_only":true,"concurrency":8,"stop_on_error":false,"confirm_write":true,"plan_hash":"synthetic"}'),
    ('unknown-object', '{'+BASE+',"future":{"a":[null,{},true]}}'),
    ('unknown-before-valid', '{"future":{"statement":null},'+BASE+'}'),
    ('unknown-duplicate', '{"future":1,'+BASE+',"future":2}'),
    ('unknown-lone-surrogate', '{'+BASE+',"future":"\\ud800"}'),
    ('unknown-invalid-utf8', ('{'+BASE+',"future":"').encode()+b'\xff"}'),
    ('unknown-deep-128', '{'+BASE+',"future":'+'['*128+'0'+']'*128+'}'),
    ('nested-spec-does-not-flatten', '{"spec":{'+BASE+'}}'),
    ('nested-spec-ignored', '{'+BASE+',"spec":{"statement":false}}'),
    ('nested-start-field-ignored', '{'+BASE+',"start":{"concurrency":false}}'),
    ('trailing-token', '{'+BASE+'} true'),
    ('targets-duplicate-nested-name', '{"statement":"SELECT","targets":[{"connection_id":"a","connection_id":"b"}]}'),
    ('target-defaults', '{"statement":"SELECT","targets":[{"connection_id":"a"}]}'),
    ('target-sequence-short', '{"statement":"SELECT","targets":[["a"]]}'),
    ('target-sequence-full', '{"statement":"SELECT","targets":[["a",null,"off",null]]}'),
    ('target-sequence-extra', '{"statement":"SELECT","targets":[["a",null,"auto",null,1]]}'),
    ('target-null', '{"statement":"SELECT","targets":[null]}'),
    ('target-missing-id', '{"statement":"SELECT","targets":[{}]}'),
    ('target-cluster-null', '{"statement":"SELECT","targets":[{"connection_id":"a","cluster_mode":null}]}'),
    ('target-cluster-unit-map', '{"statement":"SELECT","targets":[{"connection_id":"a","cluster_mode":{"custom":null}}]}'),
    ('target-cluster-bad-unit', '{"statement":"SELECT","targets":[{"connection_id":"a","cluster_mode":{"auto":true}}]}'),
    ('target-cluster-wrong-case', '{"statement":"SELECT","targets":[{"connection_id":"a","cluster_mode":"Auto"}]}'),
    ('params-defaults', '{'+BASE+',"params":[{"name":"x","values":["1","2"]}]}'),
    ('params-sequence-short', '{'+BASE+',"params":[["x",["1"]]]}'),
    ('params-sequence-full', '{'+BASE+',"params":[["x",["1"],"raw",false]]}'),
    ('params-unit-map', '{'+BASE+',"params":[{"name":"x","values":["1"],"type":{"number":null}}]}'),
    ('params-type-null', '{'+BASE+',"params":[{"name":"x","values":[],"type":null}]}'),
    ('params-escape-null', '{'+BASE+',"params":[{"name":"x","values":[],"escape":null}]}'),
    ('params-bad-value', '{'+BASE+',"params":[{"name":"x","values":[1]}]}'),
    ('params-duplicate-values', '{'+BASE+',"params":[{"name":"x","values":[],"values":["1"]}]}'),
    ('precedence-bad-spec-before-bad-start', '{"statement":false,"targets":[],"concurrency":false}'),
    ('precedence-bad-start-before-bad-spec', '{"concurrency":false,"statement":false,"targets":[]}'),
    ('precedence-missing-spec-bad-start', '{"concurrency":false}'),
    ('precedence-bad-target-before-bad-start', '{"statement":"SELECT","targets":[null],"stop_on_error":null}'),
    ('precedence-duplicate-spec-before-bad-start', '{"statement":"a","statement":"b","targets":[],"confirm_write":null}'),
    ('precedence-duplicate-spec-before-unknown-syntax', '{"statement":"a","statement":"b","targets":[],"future":}'),
    ('precedence-duplicate-spec-before-duplicate-start', '{"statement":"a","statement":"b","targets":[],"concurrency":1,"concurrency":2}'),
    ('precedence-bad-spec-before-unknown-syntax', '{"statement":false,"targets":[],"future":}'),
    ('precedence-null-statement-before-bad-target', '{"statement":null,"targets":[null]}'),
    ('precedence-bad-target-before-null-statement', '{"targets":[null],"statement":null}'),
    ('precedence-null-statement-before-unknown-surrogate', '{"statement":null,"targets":[],"future":"\\ud800"}'),
    ('precedence-unknown-surrogate-before-null-statement', '{"future":"\\ud800","statement":null,"targets":[]}'),
]
# Every key gets duplicates with valid values and first-null/last-valid, plus
# null/type probes. Repeating root start fields is deliberately unknown to Spec.
FIELDS = {
    'statement': ('"first"','"last"'), 'targets': ('[]','[{"connection_id":"last"}]'),
    'params': ('[]','[{"name":"x","values":["1"]}]'),
    'max_rows': ('1','2'), 'timeout_ms': ('1','2'), 'mask': ('false','true'),
    'read_only': ('false','true'), 'concurrency': ('1','2'),
    'stop_on_error': ('false','true'), 'confirm_write': ('false','true'),
    'plan_hash': ('"first"','"last"'),
}
for field, (first,last) in FIELDS.items():
    extras = []
    if field != 'statement': extras.append('"statement":"SELECT"')
    if field != 'targets': extras.append('"targets":[]')
    prefix = ','.join(extras)
    if prefix: prefix += ','
    for suffix,a,b in [('valid',first,last),('first-null','null',last),('last-null',first,'null')]:
        CASES.append(('duplicate-'+field+'-'+suffix,'{'+prefix+'"'+field+'":'+a+',"'+field+'":'+b+'}'))
    for kind,value in [('null','null'),('array','[]'),('object','{}'),('wrong-string','"wrong"')]:
        CASES.append((field+'-'+kind,'{'+prefix+'"'+field+'":'+value+'}'))
    CASES.append(('duplicate-'+field+'-malformed-tail','{'+prefix+'"'+field+'":'+first+',"'+field+'":'))
for field in ['concurrency','max_rows','timeout_ms']:
    for name,value in [('negative','-1'),('float','1.0'),('negative-zero','-0'),('u64-max','18446744073709551615'),('u64-overflow','18446744073709551616')]:
        CASES.append((field+'-'+name,'{'+BASE+',"'+field+'":'+value+'}'))
for name, body in CASES:
    raw = body if isinstance(body,bytes) else body.encode()
    for schema in ['MultiRunSpec','StartMultiRunReq','MultiRunSpecPlain','StartMultiRunReqPlain']:
        print(json.dumps({'id':schema+'-'+name,'schema':schema,'bytes':list(raw)},separators=(',',':')))
