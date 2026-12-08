package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"otto/internal/secrets"
	"time"
)

func main() {
	source := flag.String("source", "", "explicit read-only legacy secrets.json")
	dst := flag.String("destination", "", "fresh inert validation-only snapshot profile")
	flag.Parse()
	if *source == "" || *dst == "" || flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "explicit --source and --destination required")
		os.Exit(2)
	}
	key := secrets.NewMasterKeyCell(secrets.KeychainMasterKey{Backend: secrets.NewNativeBackend()}, 8*time.Second, 30*time.Second)
	report, e := secrets.MigrateCopy(context.Background(), secrets.MigrationOptions{Source: *source, Destination: *dst, Key: key})
	if e != nil {
		fmt.Fprintln(os.Stderr, "credential copy failed:", e)
		os.Exit(1)
	}
	if e = json.NewEncoder(os.Stdout).Encode(report); e != nil {
		os.Exit(1)
	}
}
