#!/usr/bin/env python3
"""Synthetic source oracle vectors; prints JSONL only, no app/tool execution."""
import json


def emit(name, schema, body):
    raw = body if isinstance(body, bytes) else body.encode()
    print(json.dumps({'id': name, 'schema': schema, 'bytes': list(raw)}, separators=(',', ':')))


cases = [
    ('empty', ''), ('missing', '{}'), ('case', '{"Password":"synthetic"}'),
    ('null', '{"password":null}'), ('bool', '{"password":true}'),
    ('string-array', '{"password":[]}'), ('string-map', '{"password":{}}'),
    ('invalid-utf8', b'{"password":"\xff"}'),
    ('invalid-utf8-before-bad-escape', b'{"password":"\xff\\q"}'),
    ('leading-surrogate', '{"password":"\\ud800"}'),
    ('trailing-surrogate', '{"password":"\\udc00"}'),
    ('leading-wrong-pair', '{"password":"\\ud800\\u0041"}'),
    ('valid-pair', '{"password":"\\ud83d\\ude80"}'),
    ('unknown-lone', '{"password":"synthetic","unknown":"\\ud800"}'),
    ('unknown-bad-escape', '{"password":"synthetic","unknown":"\\q"}'),
    ('unknown-trailing-comma', '{"password":"synthetic","unknown":[1,]}'),
    ('unknown-deep', '{"password":"synthetic","unknown":' + '['*256+'0'+']'*256+'}'),
    ('duplicate', '{"password":"synthetic","password":'),
    ('early-type', '{"password":true,"later":'),
    ('positional-missing-option', '["synthetic"]'),
    ('positional-option', '["synthetic",null]'),
    ('positional-extra', '["synthetic",null,1]'),
    ('trailing', '{"password":"synthetic"} true'),
    ('missing-colon', '{"password" "synthetic"}'),
    ('malformed-number', '{"password":01}'),
]
for name, body in cases:
    emit('onboard-'+name, 'OnboardRootReq', body)
for number in ['0','-0','1.0','1e0','-1.5','1e100','1e400','9223372036854775807','9223372036854775808','18446744073709551615','18446744073709551616','-9223372036854775808','-9223372036854775809']:
    emit('revision-'+number, 'Revision', '{"revision":'+number+'}')
for name, body in [('string','"connection"'),('unit-map','{"connection":null}'),('multi-map','{"connection":null,"mcp_server":null}'),('empty-map','{}'),('bad-unit','{"connection":true}'),('unknown','"unknown"'),('bool','true'),('null','null')]:
    emit('enum-'+name,'ResourceKind',body)
for name, body in [('duplicate','{"key":"first","key":"last"}'),('early-bad','{"key":null,"key":"last"}'),('surrogate','{"key":"\\ud800"}')]:
    emit('map-'+name,'StringMap',body)
for depth in [126,127,128]:
    emit('typed-depth-'+str(depth),'ValueReq','{"value":'+'['*depth+'0'+']'*depth+'}')

rule = {"id":"r","subject_kind":"user","subject_id":"u","effect":"allow","operations":["read"],"grantable_operations":[]}
def policy(rule_value):
    return {"kind":"connection","resource_id":"c","mode":"enforced","revision":1,"rules":[rule_value]}
for name, changed in [("valid",{}),("wrong-array",{"operations":{}}),("wrong-array-element",{"operations":[False]}),("missing-id",{"id":None}),("enum-map",{"effect":{"allow":None}}),("unknown-unicode",{"extra":"\ud800"})]:
    current = dict(rule, **changed)
    if name == "missing-id":
        del current["id"]
    emit("access-"+name,"AccessPolicy",json.dumps(policy(current),separators=(',',':')))
emit("access-early-then-syntax","AccessPolicy",json.dumps(policy(dict(rule,operations=[False])),separators=(',',':'))[:-1]+',"later":')
