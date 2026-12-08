#!/bin/bash
# Fake aws CLI for otto-aws tests. Logs env+argv, answers by subcommand.
dir="$(cd "$(dirname "$0")" && pwd)"
echo "PROFILE=${AWS_PROFILE-<unset>} REGION=${AWS_REGION-<unset>} AKID=${AWS_ACCESS_KEY_ID-<unset>} SECRET=${AWS_SECRET_ACCESS_KEY-<unset>} TOKEN=${AWS_SESSION_TOKEN-<unset>} ARGS=$*" >> "$dir/calls.log"
case "$1 $2" in
  "--version ")
    echo "aws-cli/2.17.0 Python/3.11.9 Darwin/24.0.0 exe/arm64"; exit 0;;
  "sts get-caller-identity")
    if [ "$AWS_PROFILE" = "expired" ]; then
      echo "Error loading SSO Token: Token for https://corp.awsapps.com/start does not exist" >&2; exit 255
    fi
    echo '{"UserId": "AROAEXAMPLE:otto", "Account": "123456789012", "Arn": "arn:aws:sts::123456789012:assumed-role/Dev/otto"}'; exit 0;;
  "s3api list-buckets")
    echo '{"Buckets": [{"Name": "logs-prod", "CreationDate": "2021-03-01T10:00:00+00:00"}, {"Name": "unrelated-private", "CreationDate": "2021-03-01T10:00:00+00:00"}], "Owner": {"ID": "x"}}'; exit 0;;
  "s3api list-objects-v2")
    echo '{"Contents": [{"Key": "logs/app.log", "LastModified": "2024-01-02T00:00:00+00:00", "ETag": "\"abc\"", "Size": 11, "StorageClass": "STANDARD"}], "CommonPrefixes": [{"Prefix": "logs/2024/"}], "IsTruncated": false}'; exit 0;;
  "s3api head-object")
    echo '{"ContentLength": 11, "ContentType": "text/plain", "LastModified": "2024-01-02T00:00:00+00:00", "ETag": "\"abc\"", "Metadata": {}}'; exit 0;;
  "s3api get-object")
    # outfile is the last positional before the appended `--output json`
    for a in "$@"; do [ "$a" = "--output" ] && break; out="$a"; done
    printf 'hello world' > "$out"
    echo '{"ContentType": "text/plain", "ContentLength": 11, "ContentRange": "bytes 0-10/11", "ETag": "\"abc\""}'; exit 0;;
  "s3 cp")
    if [ "$3" = "-" ]; then
      # streamed upload (F9): the body arrives on stdin
      cat > "$dir/upload.$AWS_PROFILE"; exit 0
    fi
    printf 'hello world'; exit 0;;
  "s3api list-multipart-uploads")
    echo "{\"Uploads\": [{\"Key\": \"up/big.bin\", \"UploadId\": \"u-1\", \"Initiated\": \"$(date -u +%Y-%m-%dT%H:%M:%S+00:00)\"}]}"; exit 0;;
  "s3api create-multipart-upload"|"s3api upload-part"|"s3api complete-multipart-upload"|"s3api abort-multipart-upload"|"s3api put-object")
    # Model the already-normal owned multipart protocol, not a canned HTTP 201.
    # Actual argv stays in calls.log above; never fabricate legacy s3-cp calls.
    operation="$2"; bucket=; key=; upload=; number=; body=; length=; manifest=; condition=; json_source=; json_mode=
    shift 2
    while [ "$#" -gt 0 ]; do
      case "$1" in
        --bucket=*) bucket=${1#--bucket=};;
        --key=*) key=${1#--key=};;
        --upload-id=*) upload=${1#--upload-id=};;
        --bucket) shift; bucket=$1;;
        --key) shift; key=$1;;
        --upload-id) shift; upload=$1;;
        --part-number) shift; number=$1;;
        --body) shift; body=$1;;
        --cli-input-json) shift; json_source=${1#file://};;
        --cli-binary-format) shift; json_mode=$1;;
        --content-length) shift; length=$1;;
        --multipart-upload) shift; manifest=${1#file://};;
        --if-none-match) shift; condition=$1;;
        --output) shift; [ "$1" = json ] || exit 252;;
        --content-type=*|--checksum-algorithm=*|--checksum-type=*) :;;
        ?*|'') echo "fake aws: unsupported multipart argument: $1" >&2; exit 252;;
      esac
      shift
    done
    [ -n "$bucket" ] && [ -n "$key" ] || exit 252
    profile=${AWS_PROFILE:-default}
    state="$dir/multipart.$profile.u-1"
    if [ -n "$json_source" ]; then
      [ -z "$body$manifest" ] || exit 252
      # Keep the existing file-body simulator for artifact callers. JSON/FIFO
      # calls exec one bounded parser; only the fake REMOTE multipart state persists bytes.
      exec /usr/bin/python3 -I -S -c 'import sys, os, json, base64, stat, signal
from pathlib import Path
signal.alarm(8)
directory,profile,state,operation,bucket,key,upload,number,length,path,mode,condition=sys.argv[1:]
if mode != "base64": raise SystemExit(252)
document=None
for _ in range(2):
    with open(path,"r",encoding="utf-8") as source:
        if not stat.S_ISFIFO(os.fstat(source.fileno()).st_mode): raise SystemExit(252)
        current=json.load(source)
    if document is not None and current != document: raise SystemExit(252)
    document=current
root=Path(directory);state=Path(state)
if operation == "put-object":
    if set(document)!={"Body"} or length!="0" or base64.b64decode(document["Body"],validate=True)!=b"": raise SystemExit(252)
    (root/("upload."+profile)).write_bytes(b"")
    print(json.dumps({"ETag":"empty-object"}));raise SystemExit(0)
if upload!="u-1" or not (state/"count").is_file() or (state/"bucket").read_text()!=bucket or (state/"key").read_text()!=key: raise SystemExit(252)
count=int((state/"count").read_text())
if operation == "upload-part":
    if set(document)!={"Body"} or int(number)!=count+1: raise SystemExit(252)
    raw=base64.b64decode(document["Body"],validate=True)
    if len(raw)!=int(length) or len(raw)>5*1024*1024: raise SystemExit(252)
    # Fake REMOTE multipart persistence, not daemon request-payload spooling.
    (state/("part."+number)).write_bytes(raw)
    (state/"count").write_text(number)
    maximum=root/("part-max."+profile)
    prior=int(maximum.read_text()) if maximum.exists() else 0
    maximum.write_text(str(max(prior,len(raw))))
    print(json.dumps({"ETag":"part-"+number}));raise SystemExit(0)
if operation!="complete-multipart-upload" or count<=0 or set(document)!={"MultipartUpload"}: raise SystemExit(252)
expected={"Parts":[{"ETag":"part-"+str(i),"PartNumber":i} for i in range(1,count+1)]}
if document["MultipartUpload"]!=expected: raise SystemExit(252)
published=root/("upload."+profile)
if condition=="*" and published.exists():
    sys.stderr.write("An error occurred (PreconditionFailed) when calling the CompleteMultipartUpload operation: fixture object exists\n");raise SystemExit(254)
with open(state/"published","wb") as output:
    for i in range(1,count+1): output.write((state/("part."+str(i))).read_bytes())
os.replace(state/"published",published)
(root/("part-count."+profile)).write_text(str(count))
for i in range(1,count+1): (state/("part."+str(i))).unlink()
for name in ["count","bucket","key"]: (state/name).unlink()
state.rmdir()
print(json.dumps({"ETag":"published-object"}))
' "$dir" "$profile" "$state" "$operation" "$bucket" "$key" "$upload" "$number" "$length" "$json_source" "$json_mode" "$condition"
    fi
    case "$operation" in
      create-multipart-upload)
        mkdir -m 700 "$state" || exit 252
        printf '%s' "$bucket" > "$state/bucket"
        printf '%s' "$key" > "$state/key"
        printf '0' > "$state/count"
        printf '{"UploadId":"u-1"}';;
      upload-part)
        [ "$upload" = u-1 ] && [ -f "$state/count" ] && [ -f "$body" ] || exit 252
        [ "$(cat "$state/bucket")" = "$bucket" ] && [ "$(cat "$state/key")" = "$key" ] || exit 252
        count=$(cat "$state/count"); expected=$((count + 1))
        [ "$number" = "$expected" ] && [ "$(wc -c < "$body" | tr -d ' ')" = "$length" ] || exit 252
        previous=0; [ ! -f "$dir/part-max.$profile" ] || previous=$(cat "$dir/part-max.$profile")
        if [ "$length" -gt "$previous" ]; then printf '%s' "$length" > "$dir/part-max.$profile"; fi
        cp "$body" "$state/part.$number" || exit 252
        printf '%s' "$number" > "$state/count"
        printf '{"ETag":"part-%s"}' "$number";;
      complete-multipart-upload)
        [ "$upload" = u-1 ] && [ -f "$state/count" ] && [ -f "$manifest" ] || exit 252
        [ "$(cat "$state/bucket")" = "$bucket" ] && [ "$(cat "$state/key")" = "$key" ] || exit 252
        count=$(cat "$state/count"); [ "$count" -gt 0 ] || exit 252
        expected='{"Parts":['; separator=; i=1
        while [ "$i" -le "$count" ]; do
          [ -f "$state/part.$i" ] || exit 252
          expected="$expected$separator{\"ETag\":\"part-$i\",\"PartNumber\":$i}"
          separator=,; i=$((i + 1))
        done
        expected="$expected]}"
        [ "$(cat "$manifest")" = "$expected" ] || exit 252
        if [ "$condition" = '*' ] && [ -f "$dir/upload.$profile" ]; then
          echo 'An error occurred (PreconditionFailed) when calling the CompleteMultipartUpload operation: fixture object exists' >&2; exit 254
        fi
        : > "$state/published"
        i=1; while [ "$i" -le "$count" ]; do cat "$state/part.$i" >> "$state/published" || exit 252; i=$((i + 1)); done
        mv "$state/published" "$dir/upload.$profile" || exit 252
        printf '%s' "$count" > "$dir/part-count.$profile"
        rm -f "$state"/part.* "$state/count" "$state/bucket" "$state/key"
        rmdir "$state" || exit 252
        printf '{"ETag":"published-object"}';;
      abort-multipart-upload)
        # Retain legacy administrative abort behavior for absent fixture uploads.
        # Active owned state must match and be removed before cleanup succeeds.
        if [ -d "$state" ]; then
          [ "$upload" = u-1 ] && [ "$(cat "$state/bucket")" = "$bucket" ] && [ "$(cat "$state/key")" = "$key" ] || exit 252
          rm -f "$state"/part.* "$state/published" "$state/count" "$state/bucket" "$state/key"
          rmdir "$state" || exit 252
        fi
        printf '%s' "$upload" > "$dir/aborted.$profile";;
      put-object)
        # Production uses this only for an exact empty body, not a multipart bypass.
        [ "$length" = 0 ] && [ -f "$body" ] && [ "$(wc -c < "$body" | tr -d ' ')" = 0 ] || exit 252
        cat "$body" > "$dir/upload.$profile" || exit 252
        printf '{"ETag":"empty-object"}';;
    esac
    exit 0;;
  "sqs list-queues")
    echo '{"QueueUrls": ["https://sqs.eu-west-1.amazonaws.com/123456789012/orders"]}'; exit 0;;
  "sqs receive-message")
    echo '{"Messages": [{"MessageId": "m-1", "ReceiptHandle": "rh", "Body": "{}", "Attributes": {"ApproximateReceiveCount": "1"}}]}'; exit 0;;
  "configure export-credentials")
    # The spawn-count tests' profiles export creds (slowly, so a fan-out that
    # does not single-flight would visibly start several exports).
    case "$AWS_PROFILE" in regions-*)
      sleep 0.3
      echo '{"Version": 1, "AccessKeyId": "ASIAEXPORTEDEXAMPLE", "SecretAccessKey": "exportedSecretExample0000000000000000000", "SessionToken": "tok", "Expiration": "2099-01-01T00:00:00Z"}'; exit 0;;
    esac
    echo "fake aws: unhandled: $*" >&2; exit 252;;
  "ec2 describe-regions")
    echo '{"Regions": [{"RegionName": "eu-west-1"}, {"RegionName": "us-east-1"}, {"RegionName": "ap-south-1"}]}'; exit 0;;
  "ec2 describe-instances")
    case "$AWS_PROFILE" in regions-*)
      echo '{"Reservations": [{"Instances": [{"InstanceId": "i-0abc", "InstanceType": "t3.micro", "State": {"Name": "running"}}]}]}'; exit 0;;
    esac
    echo "An error occurred (UnauthorizedOperation) when calling the DescribeInstances operation: You are not authorized to perform this operation." >&2; exit 254;;
  "athena list-work-groups")
    echo '{"WorkGroups": [{"Name": "primary", "State": "ENABLED"}]}'; exit 0;;
  "eks list-clusters")
    echo '{"clusters": ["prod-eu"]}'; exit 0;;
  "rds describe-db-instances")
    echo '{"DBInstances": [{"DBInstanceIdentifier": "orders-db", "DBInstanceClass": "db.r6g.large", "Engine": "postgres", "EngineVersion": "15.4", "DBInstanceStatus": "available", "AvailabilityZone": "eu-west-1a", "MultiAZ": true, "AllocatedStorage": 100, "Endpoint": {"Address": "orders-db.abc.eu-west-1.rds.amazonaws.com", "Port": 5432}, "InstanceCreateTime": "2024-01-10T08:00:00+00:00", "TagList": [{"Key": "env", "Value": "prod"}]}]}'; exit 0;;
  "cloudwatch get-metric-data")
    # keep a copy of the --metric-data-queries file:// document for assertions
    prev=""; for a in "$@"; do if [ "$prev" = "--metric-data-queries" ]; then cp "${a#file://}" "$dir/queries.json"; fi; prev="$a"; done
    echo '{"MetricDataResults": [{"Id": "messages_sent", "Label": "Sent", "Timestamps": ["2024-06-01T10:00:00+00:00"], "Values": [3.0], "StatusCode": "Complete"}], "Messages": []}'; exit 0;;
  "eks update-kubeconfig")
    # find --kubeconfig <path> and write a stub file there
    prev=""; for a in "$@"; do if [ "$prev" = "--kubeconfig" ]; then echo "apiVersion: v1" > "$a"; fi; prev="$a"; done
    echo "Added new context to $a"; exit 0;;
  *)
    echo "fake aws: unhandled: $*" >&2; exit 252;;
esac
