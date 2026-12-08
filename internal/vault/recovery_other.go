//go:build !darwin && !linux

package vault

func createRecoveryIgnore(string, string) bool        { return false }
func writeLight(string, string, []byte) error         { return unsupportedFiles() }
func writeBlob(string, string, []byte, *string) error { return unsupportedFiles() }
func unlinkRecovery(string, string)                   {}
func recoveryReadSync(string, string) ([]byte, error) { return nil, unsupportedFiles() }
func appendPathIndex(string, []pathIndexLine)         {}

func recoveryWrite(string, string, []byte) error { return unsupportedFiles() }
func removeRecovery(string, string) error        { return unsupportedFiles() }
