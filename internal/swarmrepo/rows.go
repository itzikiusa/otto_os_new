package swarmrepo

const agentColumns = `id,swarm_id,workspace_id,name,title,reports_to,provider,model,soul_name,soul_md,specialization,scope_md,skills_json,schedule_json,cwd_mode,avatar,status,order_idx,created_by,created_at,updated_at`

func scanAgent(row scanner) (SwarmAgent, error) {
	var v SwarmAgent
	var rawSkills string
	var rawSchedule *string
	var rawCreatedAt string
	var rawUpdatedAt string
	e := row.Scan(&v.ID, &v.SwarmID, &v.WorkspaceID, &v.Name, &v.Title, &v.ReportsTo, &v.Provider, &v.Model, &v.SoulName, &v.SoulMD, &v.Specialization, &v.ScopeMD, &rawSkills, &rawSchedule, &v.CWDMode, &v.Avatar, &v.Status, &v.OrderIdx, &v.CreatedBy, &rawCreatedAt, &rawUpdatedAt)
	if e != nil {
		return v, e
	}
	v.Skills, e = jsonColumn(rawSkills)
	if e != nil {
		return v, e
	}
	if rawSchedule != nil {
		value, err := jsonColumn(*rawSchedule)
		if err != nil {
			return v, err
		}
		v.Schedule = &value
	}
	v.CreatedAt, e = timestamp(rawCreatedAt)
	if e != nil {
		return v, e
	}
	v.UpdatedAt, e = timestamp(rawUpdatedAt)
	if e != nil {
		return v, e
	}
	return v, nil
}

const taskColumns = `id,project_id,swarm_id,workspace_id,title,description,assignee_agent_id,status,priority,parent_task_id,depends_on_json,labels_json,result_ref,delegated,attempts,order_idx,created_by,created_at,updated_at`

func scanTask(row scanner) (SwarmTask, error) {
	var v SwarmTask
	var rawDependsOn string
	var rawLabels string
	var rawDelegated int64
	var rawCreatedAt string
	var rawUpdatedAt string
	e := row.Scan(&v.ID, &v.ProjectID, &v.SwarmID, &v.WorkspaceID, &v.Title, &v.Description, &v.AssigneeAgentID, &v.Status, &v.Priority, &v.ParentTaskID, &rawDependsOn, &rawLabels, &v.ResultRef, &rawDelegated, &v.Attempts, &v.OrderIdx, &v.CreatedBy, &rawCreatedAt, &rawUpdatedAt)
	if e != nil {
		return v, e
	}
	v.DependsOn, e = jsonColumn(rawDependsOn)
	if e != nil {
		return v, e
	}
	v.Labels, e = jsonColumn(rawLabels)
	if e != nil {
		return v, e
	}
	v.Delegated = rawDelegated != 0
	v.CreatedAt, e = timestamp(rawCreatedAt)
	if e != nil {
		return v, e
	}
	v.UpdatedAt, e = timestamp(rawUpdatedAt)
	if e != nil {
		return v, e
	}
	return v, nil
}

const runColumns = `id,swarm_id,workspace_id,project_id,task_id,agent_id,session_id,kind,trigger,status,attempt,summary,result_json,error,tokens_input,tokens_output,cost_usd,enqueued_at,started_at,finished_at`

func scanRun(row scanner) (SwarmRun, error) {
	var v SwarmRun
	var rawResult *string
	var rawEnqueuedAt string
	var rawStartedAt *string
	var rawFinishedAt *string
	e := row.Scan(&v.ID, &v.SwarmID, &v.WorkspaceID, &v.ProjectID, &v.TaskID, &v.AgentID, &v.SessionID, &v.Kind, &v.Trigger, &v.Status, &v.Attempt, &v.Summary, &rawResult, &v.Error, &v.TokensInput, &v.TokensOutput, &v.CostUSD, &rawEnqueuedAt, &rawStartedAt, &rawFinishedAt)
	if e != nil {
		return v, e
	}
	if rawResult != nil {
		value, err := jsonColumn(*rawResult)
		if err != nil {
			return v, err
		}
		v.Result = &value
	}
	v.EnqueuedAt, e = timestamp(rawEnqueuedAt)
	if e != nil {
		return v, e
	}
	if rawStartedAt != nil {
		value, err := timestamp(*rawStartedAt)
		if err != nil {
			return v, err
		}
		v.StartedAt = &value
	}
	if rawFinishedAt != nil {
		value, err := timestamp(*rawFinishedAt)
		if err != nil {
			return v, err
		}
		v.FinishedAt = &value
	}
	return v, nil
}

const messageColumns = `id,swarm_id,workspace_id,project_id,task_id,run_id,author_agent_id,author_user_id,to_agent_id,kind,body,meta_json,created_at`

func scanMessage(row scanner) (SwarmMessage, error) {
	var v SwarmMessage
	var rawMeta string
	var rawCreatedAt string
	e := row.Scan(&v.ID, &v.SwarmID, &v.WorkspaceID, &v.ProjectID, &v.TaskID, &v.RunID, &v.AuthorAgentID, &v.AuthorUserID, &v.ToAgentID, &v.Kind, &v.Body, &rawMeta, &rawCreatedAt)
	if e != nil {
		return v, e
	}
	v.Meta, e = jsonColumn(rawMeta)
	if e != nil {
		return v, e
	}
	v.CreatedAt, e = timestamp(rawCreatedAt)
	if e != nil {
		return v, e
	}
	return v, nil
}

const goalColumns = `id,swarm_id,workspace_id,project_id,task_id,kind,title,description,metric,comparator,target_value,block_value,verify_cmd,max_retries,blocking,status,verdict_json,iterations,order_idx,created_by,created_at,updated_at`

func scanGoal(row scanner) (SwarmGoal, error) {
	var v SwarmGoal
	var rawBlocking int64
	var rawVerdict *string
	var rawCreatedAt string
	var rawUpdatedAt string
	e := row.Scan(&v.ID, &v.SwarmID, &v.WorkspaceID, &v.ProjectID, &v.TaskID, &v.Kind, &v.Title, &v.Description, &v.Metric, &v.Comparator, &v.TargetValue, &v.BlockValue, &v.VerifyCmd, &v.MaxRetries, &rawBlocking, &v.Status, &rawVerdict, &v.Iterations, &v.OrderIdx, &v.CreatedBy, &rawCreatedAt, &rawUpdatedAt)
	if e != nil {
		return v, e
	}
	v.Blocking = rawBlocking != 0
	if rawVerdict != nil {
		value, err := jsonColumn(*rawVerdict)
		if err != nil {
			return v, err
		}
		v.Verdict = &value
	}
	v.CreatedAt, e = timestamp(rawCreatedAt)
	if e != nil {
		return v, e
	}
	v.UpdatedAt, e = timestamp(rawUpdatedAt)
	if e != nil {
		return v, e
	}
	return v, nil
}

const triggerColumns = `id,swarm_id,workspace_id,channel,match_chat,keyword,repo_path,auto_start,reply,enabled,created_by,created_at,updated_at`

func scanTrigger(row scanner) (SwarmChannelTrigger, error) {
	var v SwarmChannelTrigger
	var rawAutoStart int64
	var rawReply int64
	var rawEnabled int64
	var rawCreatedAt string
	var rawUpdatedAt string
	e := row.Scan(&v.ID, &v.SwarmID, &v.WorkspaceID, &v.Channel, &v.MatchChat, &v.Keyword, &v.RepoPath, &rawAutoStart, &rawReply, &rawEnabled, &v.CreatedBy, &rawCreatedAt, &rawUpdatedAt)
	if e != nil {
		return v, e
	}
	v.AutoStart = rawAutoStart != 0
	v.Reply = rawReply != 0
	v.Enabled = rawEnabled != 0
	v.CreatedAt, e = timestamp(rawCreatedAt)
	if e != nil {
		return v, e
	}
	v.UpdatedAt, e = timestamp(rawUpdatedAt)
	if e != nil {
		return v, e
	}
	return v, nil
}
