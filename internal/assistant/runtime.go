package assistant

import (
	"context"
	"errors"

	"otto/internal/agentpolicy"
	"otto/internal/assistantrepo"
	"otto/internal/memory"
	"otto/internal/personalagents"
	"otto/internal/sessionmanager"
	"otto/internal/state"
)

// RuntimeOptions binds the existing daemon services; Memory and Engine remain
// borrowed and must outlive this runtime. Home is an explicitly captured value
// (an empty captured value means no Hermes directory), never an ambient fallback.
type RuntimeOptions struct {
	Threads ThreadOptions
	Memory  *memory.Service
	Engine  *personalagents.Engine
	Policy  *agentpolicy.Service
	Home    *string
}
type Runtime struct {
	threads     *Threads
	memories    *Memories
	tasks       *Tasks
	actions     *TaskActions
	delegations *Delegations
	files       *Attachments
	tools       *AgentTools
	supervisor  *TaskSupervisor
	engine      *personalagents.Engine
	policy      *agentpolicy.Service
	home        string
}

func NewRuntime(parent context.Context, o RuntimeOptions) (*Runtime, error) {
	if parent == nil || o.Home == nil || o.Memory == nil || !o.Memory.UsesStore(o.Threads.Store) || o.Engine == nil || !o.Engine.DependenciesMatch(o.Threads.Store, o.Threads.Manager, o.Policy, o.Threads.Events) {
		return nil, errors.New("assistant runtime: same actual host services, captured home and lifetime required")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	threads, e := NewThreads(parent, o.Threads)
	if e != nil {
		return nil, e
	}
	fail := func(e error) (*Runtime, error) { _ = threads.Close(context.Background()); return nil, e }
	memories, e := NewMemories(o.Memory, threads)
	if e != nil {
		return fail(e)
	}
	tasks, e := NewTasks(threads)
	if e != nil {
		return fail(e)
	}
	actions, e := NewTaskActions(tasks, memories)
	if e != nil {
		return fail(e)
	}
	delegations, e := NewDelegations(tasks, o.Engine, o.Policy)
	if e != nil {
		return fail(e)
	}
	files, e := NewAttachments(threads)
	if e != nil {
		return fail(e)
	}
	tools, e := NewAgentTools(memories, tasks, delegations)
	if e != nil {
		return fail(e)
	}
	supervisor, e := NewTaskSupervisor(parent, actions, files)
	if e != nil {
		return fail(e)
	}
	return &Runtime{threads: threads, memories: memories, tasks: tasks, actions: actions, delegations: delegations, files: files, tools: tools, supervisor: supervisor, engine: o.Engine, policy: o.Policy, home: *o.Home}, nil
}
func (r *Runtime) Start() error { return r.supervisor.Start() }

// Stop/join HTTP and tool producers first. Close then cancels/joins scans and
// thread drivers; later Close calls can resume observing a timed-out join.
func (r *Runtime) Close(ctx context.Context) error {
	if e := r.supervisor.Close(ctx); e != nil {
		return e
	}
	return r.threads.Close(ctx)
}
func (r *Runtime) Store() *state.Store              { return r.threads.o.Store }
func (r *Runtime) Manager() *sessionmanager.Manager { return r.threads.o.Manager }
func (r *Runtime) Repo() *assistantrepo.Repo        { return r.threads.repo }
func (r *Runtime) DataDir() string                  { return r.threads.o.DataDir }
func (r *Runtime) Home() string                     { return r.home }
func (r *Runtime) Threads() *Threads                { return r.threads }
func (r *Runtime) Memories() *Memories              { return r.memories }
func (r *Runtime) Tasks() *Tasks                    { return r.tasks }
func (r *Runtime) Actions() *TaskActions            { return r.actions }
func (r *Runtime) Delegations() *Delegations        { return r.delegations }
func (r *Runtime) Attachments() *Attachments        { return r.files }
func (r *Runtime) Tools() *AgentTools               { return r.tools }
func (r *Runtime) Supervisor() *TaskSupervisor      { return r.supervisor }
func (r *Runtime) Engine() *personalagents.Engine   { return r.engine }

func (r *Runtime) AgentPolicy() *agentpolicy.Service { return r.policy }
