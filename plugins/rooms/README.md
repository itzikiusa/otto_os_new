# Otto Rooms plugin

The [UI package](ui/README.md) builds the Rooms lobby, live room views, recap archives, guest and host routes, and Start Room embed from the frozen Otto source.

The Go worker validates recap audio and screen payloads. It implements the current canonical PCM WAV and bounded JPEG checks, including declared audio duration and standard base64. It accepts version 1 request frames over private stdin/stdout with an `input` of `{kind:"audio",wav_base64,duration_ms}` or `{kind:"screen",jpeg_base64}`. It returns duration or dimensions. The validation is a standalone migration slice. Otto still owns room routes, admission, signaling, consent, archive writes, and local recognition.

```sh
go test ./...
go vet ./...
go build ./...
```

The archive index operation scans stopped recap journals on Linux and macOS. It recognizes canonical terminal rows and returns sparse byte offsets. Otto authenticates the owner, rechecks the journal identity, validates other rows with its existing event types, and owns archive recovery and all writes. The normal recap detail route uses the installed worker when the archive index preview is enabled.

The next runtime seam is the room registry and action stream. Keep the session manager authoritative for PTY ownership, spawn, input grants and revocation. Preserve capability-authenticated public paths and browser media. Recaps need a separate one-writer cutover with archive compatibility and capture-epoch cancellation.
