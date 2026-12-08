# Otto ch-go0.75 adaptation

Rebased onto the complete official Go module v0.75.0. All upstream files, tests, fixtures and license are preserved. Four production files carry the existing opt-in auxiliary result/empty handshake and Native file per-allocation adaptations. Those four upstream files are byte-identical in0.74 and0.75, so their existing adapted bytes are copied exactly; OTTO.patch is the full upstream0.75 delta.

Per-allocation bounds remain opt-in, not aggregate heap/RSS quotas. Ordinary transport decoding and upstream defaults are unchanged when flags are absent. Native file format support is qualified separately through the caller; this rebase is not live-server, compressed file or full format-matrix qualification.

OTTO-PROVENANCE.json records official archive/file hashes and computed Go Hash1 checked against the official HTTPS sumdb lookup. No module-cache or normal repository files were edited. Root owns go.mod/sum/replacement-path publication and actual ClickHouse/native oracle requalification.
