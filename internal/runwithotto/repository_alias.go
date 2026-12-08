package runwithotto

import (
	"otto/internal/runwithottorepo"
	"otto/internal/state"
)

type Run = runwithottorepo.Run

type Event = runwithottorepo.Event

type NewRun = runwithottorepo.NewRun

type Patch = runwithottorepo.Patch

type NewEvent = runwithottorepo.NewEvent

type Status = runwithottorepo.Status

type SourceKind = runwithottorepo.SourceKind

type Mode = runwithottorepo.Mode

type Origin = runwithottorepo.Origin

type OpenPRBlock = runwithottorepo.OpenPRBlock

const StatusQueued = runwithottorepo.StatusQueued

const StatusResolvingSource = runwithottorepo.StatusResolvingSource

const StatusBuildingContext = runwithottorepo.StatusBuildingContext

const StatusProvisioning = runwithottorepo.StatusProvisioning

const StatusExecuting = runwithottorepo.StatusExecuting

const StatusProving = runwithottorepo.StatusProving

const StatusReviewing = runwithottorepo.StatusReviewing

const StatusAwaitingApproval = runwithottorepo.StatusAwaitingApproval

const StatusDraftingPR = runwithottorepo.StatusDraftingPR

const StatusCompleted = runwithottorepo.StatusCompleted

const StatusFailed = runwithottorepo.StatusFailed

const StatusRejected = runwithottorepo.StatusRejected

const StatusCancelled = runwithottorepo.StatusCancelled

const SourceJira = runwithottorepo.SourceJira

const SourceConfluence = runwithottorepo.SourceConfluence

const SourceGithubPR = runwithottorepo.SourceGithubPR

const SourceGithubIssue = runwithottorepo.SourceGithubIssue

const SourceChannel = runwithottorepo.SourceChannel

const SourceProductStory = runwithottorepo.SourceProductStory

const SourceFinding = runwithottorepo.SourceFinding

const SourceTest = runwithottorepo.SourceTest

const SourceScheduledReport = runwithottorepo.SourceScheduledReport

const SingleAgent = runwithottorepo.SingleAgent

const GoalLoop = runwithottorepo.GoalLoop

const OriginSlack = runwithottorepo.OriginSlack

const OriginTelegram = runwithottorepo.OriginTelegram

const OriginWebhook = runwithottorepo.OriginWebhook

const OriginUI = runwithottorepo.OriginUI

const OriginMCP = runwithottorepo.OriginMCP

const OriginAPI = runwithottorepo.OriginAPI

const NotApproved = runwithottorepo.NotApproved

const ProofNotPassed = runwithottorepo.ProofNotPassed

const NoDraft = runwithottorepo.NoDraft

const NoRepo = runwithottorepo.NoRepo

type Repository = runwithottorepo.Repository

func NewRepository(store *state.Store) *Repository { return runwithottorepo.NewRepository(store) }
func OpenPRBlockReason(approval, proof *string, hasDraft, hasRepo bool) OpenPRBlock {
	return runwithottorepo.OpenPRBlockReason(approval, proof, hasDraft, hasRepo)
}
