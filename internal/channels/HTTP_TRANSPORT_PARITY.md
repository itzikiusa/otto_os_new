# Shared outbound HTTP transport

The pinned root Cargo reqwest0.13.5 declaration disables default features and enables json/rustls/multipart/stream/cookies/socks/query/form, without gzip/brotli/zstd/deflate. The shared Go transport therefore sets DisableCompression=true. The same immutable builder is used by senders and the receiving service; trusted host HTTP client overrides retain their own explicit behavior.

The unchanged private regression TestSharedSourceHTTPDoesNotNegotiateOrDecodeCompression first failed: Go advertised gzip and transparently decoded an unsolicited gzip response. After the one-field source-fidelity repair, focused race passed1.296s and channels/reportdelivery default race passed1.600s/2.672s. No external endpoint or user credential was used. This is bounded transport evidence, not whole-channel certification.
