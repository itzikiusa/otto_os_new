package vault

import "otto/internal/mimeguess"

func vaultAssetMIME(path string) string { return mimeguess.ForPath(path) }
