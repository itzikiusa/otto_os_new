//! Development-only upstream Apache Avro oracle. Never linked into Otto.
//! Root owns Cargo dependencies, shared target, execution and build measurements.
use apache_avro::{Schema, types::Value as A};
use base64::engine::general_purpose::STANDARD as B64;
use base64::Engine;
use serde::Deserialize;
use serde_json::{json,Value};
use std::io::{self,BufRead};
use std::collections::HashMap;

#[derive(Deserialize)]
struct Request {id:String,op:String,#[serde(default)]schema:Option<String>,#[serde(default)]value:Option<Value>,#[serde(default)]body_hex:Option<String>}
fn b64(bytes:&[u8])->String{B64.encode(bytes)}
fn num_i64(v:&Value)->Result<i64,String>{v.as_i64().ok_or_else(||"fixture requires i64".into())}
fn num_i32(v:&Value)->Result<i32,String>{num_i64(v)?.try_into().map_err(|_|"fixture requires i32".into())}
fn num_u32(v:&Value)->Result<u32,String>{v.as_u64().ok_or_else(||"fixture requires u32".to_string())?.try_into().map_err(|_|"fixture exceeds u32".into())}
fn text(v:&Value)->Result<&str,String>{v.as_str().ok_or_else(||"fixture requires string".into())}
fn factory(v:&Value)->Result<A,String>{
 let kind=text(&v["kind"])?;let value=&v["value"];
 Ok(match kind{
 "null"=>A::Null,"boolean"=>A::Boolean(value.as_bool().ok_or("fixture requires boolean")?),
 "int"=>A::Int(num_i32(value)?),"long"=>A::Long(num_i64(value)?),
 "float_bits"=>A::Float(f32::from_bits(num_u32(value)?)),
 "double_bits"=>A::Double(f64::from_bits(value.as_u64().ok_or("fixture requires u64 bits")?)),
 "bytes"=>A::Bytes(hex::decode(text(value)?).map_err(|e|e.to_string())?),
 "fixed"=>A::Fixed(v["size"].as_u64().ok_or("fixture requires fixed size")? as usize,hex::decode(text(value)?).map_err(|e|e.to_string())?),
 "string"=>A::String(text(value)?.to_string()),"enum"=>A::Enum(num_u32(&v["index"])?,text(value)?.to_string()),
 "union"=>A::Union(num_u32(&v["index"])?,Box::new(factory(value)?)),
 "array"=>A::Array(value.as_array().ok_or("fixture requires array")?.iter().map(factory).collect::<Result<Vec<_>,_>>()?),
 "map"|"record"=>{let mut fields=Vec::new();for entry in value.as_array().ok_or("fixture requires field pair list")?{let pair=entry.as_array().ok_or("fixture requires field pair")?;if pair.len()!=2{return Err("fixture field pair length".into())};fields.push((text(&pair[0])?.to_string(),factory(&pair[1])?))};if kind=="map"{A::Map(fields.into_iter().collect::<HashMap<_,_>>())}else{A::Record(fields)}},
 "date"=>A::Date(num_i32(value)?),"time_millis"=>A::TimeMillis(num_i32(value)?),"time_micros"=>A::TimeMicros(num_i64(value)?),
 "timestamp_millis"=>A::TimestampMillis(num_i64(value)?),"timestamp_micros"=>A::TimestampMicros(num_i64(value)?),"timestamp_nanos"=>A::TimestampNanos(num_i64(value)?),
 "local_timestamp_millis"=>A::LocalTimestampMillis(num_i64(value)?),"local_timestamp_micros"=>A::LocalTimestampMicros(num_i64(value)?),"local_timestamp_nanos"=>A::LocalTimestampNanos(num_i64(value)?),
 "decimal"=>A::Decimal(apache_avro::Decimal::from(hex::decode(text(value)?).map_err(|e|e.to_string())?)),
 "big_decimal"=>A::BigDecimal(text(value)?.parse().map_err(|_|"fixture invalid BigDecimal".to_string())?),
 "duration"=>A::Duration(apache_avro::Duration::new(apache_avro::Months::new(num_u32(&v["months"])?),apache_avro::Days::new(num_u32(&v["days"])?),apache_avro::Millis::new(num_u32(&v["millis"])?))),
 "uuid"=>A::Uuid(apache_avro::Uuid::parse_str(text(value)?).map_err(|e|e.to_string())?),
 _=>return Err(format!("unknown fixture kind {kind}")),
 })
}
fn projection(value:A)->Value{let debug=format!("{value:?}");let converted=avro_value_to_json(value);json!({"value_debug":debug,"compact":converted.to_string(),"pretty":serde_json::to_string_pretty(&converted).unwrap(),"converted":converted})}
fn add(target:&mut Value,extra:Value){for(k,v)in extra.as_object().unwrap(){target.as_object_mut().unwrap().insert(k.clone(),v.clone());}}
fn source_record(out:&mut Value){
 // Original decode.rs::avro_record_decodes test body and both assertions.
 let schema = r#"{"type":"record","name":"U","fields":[
            {"name":"id","type":"long"},{"name":"name","type":"string"}]}"#;
 use apache_avro::types::Record;
 use apache_avro::writer::datum::GenericDatumWriter;
 let s=Schema::parse_str(schema).unwrap();let mut rec=Record::new(&s).unwrap();rec.put("id",42i64);rec.put("name","neo");
 let body=GenericDatumWriter::builder(&s).build().unwrap().write_value_to_vec(rec).unwrap();
 let mut cursor=std::io::Cursor::new(&body);
 let value=apache_avro::reader::datum::GenericDatumReader::builder(&s).build().unwrap().read_value(&mut cursor).unwrap();
 let v=avro_value_to_json(value.clone());assert_eq!(v["id"],json!(42));assert_eq!(v["name"],json!("neo"));
 out["schema"]=json!(schema);out["body_hex"]=json!(hex::encode(&body));out["bytes_consumed"]=json!(cursor.position());out["source_assertions_passed"]=json!(2);add(out,projection(value));
}
fn run(r:Request)->Value{
 let mut out=json!({"id":r.id,"op":r.op});
 if r.op=="source_record"{source_record(&mut out);return out}
 if r.op=="direct"{match r.value.as_ref().ok_or("missing fixture value".to_string()).and_then(factory){Ok(value)=>add(&mut out,projection(value)),Err(e)=>out["fixture_error"]=json!(e)};return out}
 let Some(schema_text)=r.schema else{out["fixture_error"]=json!("missing schema");return out};out["schema"]=json!(schema_text);
 let schema=match Schema::parse_str(&schema_text){Ok(s)=>s,Err(e)=>{out["schema_error"]=json!(e.to_string());return out}};
 out["schema_debug"]=json!(format!("{schema:?}"));
 if r.op=="schema"{out["schema_ok"]=json!(true);return out}
 let body=if r.op=="roundtrip"{
  let v=match r.value.as_ref().ok_or("missing fixture value".to_string()).and_then(factory){Ok(v)=>v,Err(e)=>{out["fixture_error"]=json!(e);return out}};
  out["writer_value_debug"]=json!(format!("{v:?}"));
  let writer=match apache_avro::writer::datum::GenericDatumWriter::builder(&schema).build(){Ok(w)=>w,Err(e)=>{out["writer_build_error"]=json!(e.to_string());return out}};
  match writer.write_value_to_vec(v){Ok(b)=>b,Err(e)=>{out["writer_error"]=json!(e.to_string());return out}}
 }else if r.op=="datum"{match r.body_hex.as_ref().ok_or("missing body_hex".to_string()).and_then(|s|hex::decode(s).map_err(|e|e.to_string())){Ok(b)=>b,Err(e)=>{out["fixture_error"]=json!(e);return out}}}else{out["fixture_error"]=json!("unknown operation");return out};
 out["body_hex"]=json!(hex::encode(&body));out["body_len"]=json!(body.len());
 let reader=match apache_avro::reader::datum::GenericDatumReader::builder(&schema).build(){Ok(reader)=>reader,Err(e)=>{out["reader_build_error"]=json!(e.to_string());return out}};
 let mut cursor=std::io::Cursor::new(body);
 match reader.read_value(&mut cursor){Ok(value)=>add(&mut out,projection(value)),Err(e)=>out["decode_error"]=json!(e.to_string())};out["bytes_consumed"]=json!(cursor.position());out
}
fn main(){for line in io::stdin().lock().lines(){let line=line.unwrap();if line.is_empty(){continue};let r:Request=serde_json::from_str(&line).unwrap();let id=r.id.clone();let result=std::panic::catch_unwind(||run(r));let out=match result{Ok(v)=>v,Err(p)=>{let message=p.downcast_ref::<String>().cloned().or_else(||p.downcast_ref::<&str>().map(|s|s.to_string())).unwrap_or_else(||"non-string panic".into());json!({"id":id,"oracle_panic":message})}};println!("{}",out)}}

// BEGIN exact source mapper copy; SHA256 recorded beside this file.
fn avro_value_to_json(v: apache_avro::types::Value) -> Value {
    use apache_avro::types::Value as A;
    match v {
        A::Null => Value::Null,
        A::Boolean(b) => json!(b),
        A::Int(i) | A::Date(i) | A::TimeMillis(i) => json!(i),
        A::Long(i)
        | A::TimeMicros(i)
        | A::TimestampMillis(i)
        | A::TimestampMicros(i)
        | A::LocalTimestampMillis(i)
        | A::LocalTimestampMicros(i) => json!(i),
        A::Float(f) => json!(f),
        A::Double(f) => json!(f),
        A::Bytes(b) | A::Fixed(_, b) => json!(b64(&b)),
        A::String(s) | A::Enum(_, s) => json!(s),
        A::Uuid(u) => json!(u.to_string()),
        A::Union(_, inner) => avro_value_to_json(*inner),
        A::Array(items) => Value::Array(items.into_iter().map(avro_value_to_json).collect()),
        A::Map(m) => Value::Object(
            m.into_iter()
                .map(|(k, val)| (k, avro_value_to_json(val)))
                .collect(),
        ),
        A::Record(fields) => Value::Object(
            fields
                .into_iter()
                .map(|(k, val)| (k, avro_value_to_json(val)))
                .collect(),
        ),
        other => json!(format!("{other:?}")),
    }
}
// END exact source mapper copy.
