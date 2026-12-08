#!/usr/bin/env python3
"""Generate deterministic synthetic archives, never user/profile files."""
import io
import json
import pathlib
import zipfile


def archive(entries):
    out = io.BytesIO()
    with zipfile.ZipFile(out, "w", compression=zipfile.ZIP_DEFLATED) as writer:
        for name, body in entries:
            info = zipfile.ZipInfo(name, (1980, 1, 1, 0, 0, 0))
            info.compress_type = zipfile.ZIP_DEFLATED
            writer.writestr(info, body)
    return out.getvalue()


raw = archive([("method/SKILL.md", b"synthetic body")])
boundary = b"otto-synthetic-boundary"
multipart = (b"--" + boundary + b'\r\nContent-Disposition: form-data; name="file"; filename="skill.zip"\r\nContent-Type: application/zip\r\n\r\n' + raw + b"\r\n--" + boundary + b"--\r\n")
cases = [
    ("plain", raw),
    ("prefix_suffix", b"arbitrary prefix" + raw + b"arbitrary suffix"),
    ("multipart_embedded_zip", multipart),
    ("multipart_without_zip", b"--" + boundary + b"\r\nnot a ZIP archive\r\n--" + boundary + b"--\r\n"),
    ("normalized_parent", archive([("method/SKILL.md", b"body"), ("method/sub/../asset.txt", b"normalized")])),
    ("underflow", archive([("method/SKILL.md", b"body"), ("method/../../outside", b"reject")])),
    ("windows_separators", archive([(r"method\SKILL.md", b"body")])),
    ("windows_drive", archive([(r"C:\method\SKILL.md", b"body")])),
    ("leading_root", archive([("/method/SKILL.md", b"body")])),
]
path = pathlib.Path(__file__).with_name("fixtures.jsonl")
path.write_text("".join(json.dumps({"id": name, "hex": data.hex()}, separators=(",", ":")) + "\n" for name, data in cases))
