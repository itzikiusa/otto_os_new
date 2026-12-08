package main

type developmentOptions struct {
	DataDir, LogDir, UIAssetDir, SQLWorkerPath, DaemonPath string
	Port                                                   uint16
	SelectedPreparedDir, SelectedPreparedSHA               string
}
