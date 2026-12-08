package daemon

// Rejection fixtures share the selected immutable borrower metadata, but own
// fresh zero synchronization/lifecycle counters. They are never run or closed:
// the original fixture retains every real controller and shutdown obligation.
func proofBorrowerMetadata(source *proofRuntime) *proofRuntime {
	source.mu.Lock()
	defer source.mu.Unlock()
	return &proofRuntime{
		service:         source.service,
		legacy:          source.legacy,
		prHost:          source.prHost,
		memory:          source.memory,
		leaf:            source.leaf,
		ctx:             source.ctx,
		cancel:          source.cancel,
		closed:          source.closed,
		maintenanceDone: source.maintenanceDone,
	}
}

func notificationsBorrowerMetadata(source *notificationsRuntime) *notificationsRuntime {
	source.admission.Lock()
	defer source.admission.Unlock()
	return &notificationsRuntime{
		repo:    source.repo,
		service: source.service,
		handler: source.handler,
		ctx:     source.ctx,
		cancel:  source.cancel,
		closed:  source.closed,
	}
}

func workflowBorrowerMetadata(source *workflowRuntime) *workflowRuntime {
	source.admission.Lock()
	defer source.admission.Unlock()
	return &workflowRuntime{
		handler:        source.handler,
		channelTrigger: source.channelTrigger,
		service:        source.service,
		store:          source.store,
		triggers:       source.triggers,
		progress:       source.progress,
		usage:          source.usage,
		ctx:            source.ctx,
		cancel:         source.cancel,
		closing:        source.closing,
		done:           source.done,
	}
}

func databaseBorrowerMetadata(source *databaseRuntime) *databaseRuntime {
	// Database handler/assistant/orchestrator pointers are immutable after its
	// composition. Do not copy background WaitGroup or the owning close Once.
	return &databaseRuntime{
		handler:        source.handler,
		handlerOptions: source.handlerOptions,
		assistant:      source.assistant,
		orchestrator:   source.orchestrator,
		db:             source.db,
		syntax:         source.syntax,
		cancel:         source.cancel,
	}
}
