#!/usr/bin/env python3
"""Verify pinned bytes and reproduce the private leaf in disposable scratch."""
import hashlib
import json
from pathlib import Path
import subprocess
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parent

def digest(data):
    return hashlib.sha256(data).hexdigest()

def verify():
    provenance_bytes = (ROOT / "provenance.json").read_bytes()
    source = json.loads(provenance_bytes)
    applied = json.loads((ROOT / "applied-files.json").read_bytes())
    assert digest(provenance_bytes) == applied["upstream_provenance_sha256"]
    archive = ROOT / "upstream/x-net-v0.61.0.zip"
    assert digest(archive.read_bytes()) == source["archive_sha256"]
    with tempfile.TemporaryDirectory(prefix="otto-http2-provenance-") as temporary:
        scratch = Path(temporary)
        with zipfile.ZipFile(archive) as upstream:
            for item in source["upstream_files"]:
                data = upstream.read("golang.org/x/net@v0.61.0/" + item["path"])
                assert digest(data) == item["upstream_sha256"], item["path"]
                target = scratch / item["path"]
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_bytes(data)
        for item in applied["patches"]:
            patch = ROOT / item["path"]
            assert digest(patch.read_bytes()) == item["sha256"], item["path"]
            subprocess.run(["patch", "-s", "-p1", "-i", str(patch)], cwd=scratch, check=True)
        for item in applied["files"]:
            expected = item["sha256"]
            assert digest((scratch / item["path"]).read_bytes()) == expected, item["path"]
            assert digest((ROOT / item["path"]).read_bytes()) == expected, item["path"]
    print("Verified archive, original bytes, patches, and", len(applied["files"]), "applied files")

if __name__ == "__main__":
    verify()
