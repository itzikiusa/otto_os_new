# Neutral native host receipt boundary

This package is an explicit Wails migration adaptation, not a source independent
feature. It contains no desktop/Cocoa/WebKit dependency, HTTP binding, selected-PID
issuance or resource-counter callbacks. Receipt fields are private, inspector
binding is exact, process identity is actual current PID with UID/exe/birth checked
before and after issuance, and lifetime revocation rejects later use. JSON decoding
cannot produce a usable receipt. Installed mode additionally checks actual
canonical native executable inside the captured .app/Contents/MacOS directory;
development mode is explicitly distinct.

Go has no cross-package friend constructor. Root approved an internal trusted-Go
Issuer capability rather than a false claim that no Go package can call an
exported constructor. Nativebridge owns that capability through its real Host
lifetime and invokes Issue only after actual native attachment capture. No HTTP
or page metadata may reach NewIssuer/Issue/NativeFacts; actual native capture is
not replaceable with a generic public successful callback. The neutral boundary
keeps collector imports independent of the desktop packages.

Private nativebridge tests use an injected platform decision plus actual self
Inspector metadata to verify ownership and invalidation. They cannot certify real
AppKit objects. Root alone must run the actual Wails native capture/cohort fixture.
