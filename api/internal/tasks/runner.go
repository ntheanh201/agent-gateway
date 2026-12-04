package tasks

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"mcp-relay/api/internal/ai"
	"mcp-relay/api/internal/config"
	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/email"
	"mcp-relay/api/internal/gate"
	"mcp-relay/api/internal/httpx"
	"mcp-relay/api/internal/modelproviders"
)

// ToolExecutor is the narrow interface the runner needs for profile MCP tools.
// The profilemcp.Executor satisfies it through a thin adapter (see the wiring
// report); keeping it local avoids a hard dependency on that package.
type ToolExecutor interface {
	ListTools(ctx context.Context, profileID, userID string) ([]ai.ToolDef, error)
	CallTool(ctx context.Context, profileID, userID, toolName string, args json.RawMessage) (string, error)
}

// InferenceTurn is one persisted execution-history entry (runs.inference_turns).
type InferenceTurn struct {
	ID        string             `json:"id"`
	Type      string             `json:"type"`
	Content   string             `json:"content"`
	Timestamp string             `json:"timestamp"`
	ToolCall  *InferenceToolCall `json:"tool_call,omitempty"`
}

// InferenceToolCall is the tool_call detail embedded in an inference turn.
type InferenceToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Input     string `json:"input"`
	Output    string `json:"output"`
	Timestamp string `json:"timestamp"`
}

// Checkpoint is the resumable execution state persisted in runs.checkpoint.
type Checkpoint struct {
	Status   string            `json:"status"`
	Messages []ai.Message      `json:"messages"`
	Steps    []json.RawMessage `json:"steps"`
	System   string            `json:"system"`
	Index    int               `json:"index"`
}

// Run is a claimed runs row.
type Run struct {
	ID              string
	TaskID          string
	Name            string
	Slug            *string
	ProfileID       *string
	ModelProviderID *string
	Status          string
	Payload         []byte
	Checkpoint      []byte
	InferenceTurns  []byte
	ToolCallsCount  int
	Output          *string
	StartedAt       *time.Time
	CompletedAt     *time.Time
	CreatedAt       *time.Time
	ModifiedAt      *time.Time
}

// Runner owns the background claim loop and executes runs.
type Runner struct {
	DB        *database.DB
	Config    *config.Config
	Log       *slog.Logger
	Executor  ToolExecutor
	Providers *modelproviders.Service
	Email     *email.Service
	Validator *WebhookValidator
	Output    *OutputDeps

	// ClientFactory builds the provider client (ai.NewClient by default; the
	// field exists for tests).
	ClientFactory func(ai.Provider) (ai.Client, error)
	// Now is the clock (tests may replace it).
	Now func() time.Time

	mu         sync.Mutex
	cancel     context.CancelFunc
	pollDone   chan struct{}
	started    bool
	wg         sync.WaitGroup // in-flight run executions
	noRunCount int
	sleep      func(ctx context.Context, d time.Duration) bool
}

// NewRunner builds a task runner. exec may be nil, in which case runs execute
// without profile MCP tools.
func NewRunner(db *database.DB, cfg *config.Config, log *slog.Logger, exec ToolExecutor) *Runner {
	r := &Runner{
		DB:            db,
		Config:        cfg,
		Log:           log,
		Executor:      exec,
		Providers:     modelproviders.New(db, cfg, log),
		Email:         email.New(cfg, log),
		Validator:     NewWebhookValidator(cfg, log),
		ClientFactory: ai.NewClient,
		Now:           time.Now,
		sleep:         sleepContext,
	}
	r.Output = &OutputDeps{DB: db, Config: cfg, Log: log, Email: r.Email, Validator: r.Validator, Now: r.Now}
	return r
}

// Start recovers orphaned runs and starts the recursive claim loop. It is safe
// to call once; subsequent calls are no-ops.
func (r *Runner) Start(ctx context.Context) {
	r.mu.Lock()
	if r.started {
		r.mu.Unlock()
		return
	}
	r.started = true
	runCtx, cancel := context.WithCancel(ctx)
	r.cancel = cancel
	r.mu.Unlock()

	if r.Log != nil {
		r.Log.Info("task runner initialized")
	}
	r.recoverOrphanedRuns(runCtx)

	pollDone := make(chan struct{})
	r.mu.Lock()
	r.pollDone = pollDone
	r.mu.Unlock()
	go func() {
		defer close(pollDone)
		r.pollLoop(runCtx)
	}()
	if r.Log != nil {
		r.Log.Info("task runner started")
	}
}

// Stop cancels the loop and waits for in-flight run executions.
func (r *Runner) Stop() {
	r.mu.Lock()
	cancel := r.cancel
	pollDone := r.pollDone
	r.cancel = nil
	r.pollDone = nil
	r.started = false
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	// Wait for the poll loop to exit before waiting for executions so a
	// concurrent claim cannot race with WaitGroup.Wait.
	if pollDone != nil {
		<-pollDone
	}
	r.wg.Wait()
}

func (r *Runner) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.Default()
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Runner) pollLoop(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		run, err := r.ProcessNextPendingRun(ctx)
		if err != nil {
			r.log().Error("error in task runner poll", "error", err)
		}
		if run != nil {
			continue
		}
		r.noRunCount++
		delay := backoffDuration(r.noRunCount)
		r.log().Debug("no pending runs, backing off", "no_run_count", r.noRunCount, "timeout_ms", delay.Milliseconds())
		if !r.sleep(ctx, delay) {
			return
		}
	}
}

// sleepContext sleeps for d, returning false when the context is cancelled.
func sleepContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// backoffDuration mirrors the Node adaptive backoff:
// floor((atan(n/10)/π) * 2 * 10000) milliseconds.
func backoffDuration(noRunCount int) time.Duration {
	ms := math.Floor((math.Atan(float64(noRunCount)/10.0) / math.Pi) * 2 * 10_000)
	return time.Duration(ms) * time.Millisecond
}

// recoverOrphanedRuns resets runs stuck in `running` for more than 30 minutes.
func (r *Runner) recoverOrphanedRuns(ctx context.Context) {
	rows, err := r.DB.Query(ctx, `
		UPDATE runs SET
			status = 'pending',
			started_at = NULL
		WHERE status = 'running'
			AND started_at < NOW() - INTERVAL '30 minutes'
		RETURNING id, task_id, (checkpoint->>'status') AS checkpoint_status`)
	if err != nil {
		r.log().Error("failed to recover orphaned runs", "error", err)
		return
	}
	defer rows.Close()

	count := 0
	withCheckpoints := 0
	runIDs := []string{}
	for rows.Next() {
		var (
			id, taskID     string
			checkpointStat *string
		)
		if err := rows.Scan(&id, &taskID, &checkpointStat); err != nil {
			r.log().Error("failed to recover orphaned runs", "error", err)
			return
		}
		count++
		runIDs = append(runIDs, id)
		if checkpointStat != nil && *checkpointStat != "" {
			withCheckpoints++
		}
	}
	if err := rows.Err(); err != nil {
		r.log().Error("failed to recover orphaned runs", "error", err)
		return
	}
	if count > 0 {
		r.log().Warn("recovered orphaned runs - will resume from checkpoint", "count", count, "run_ids", runIDs, "with_checkpoints", withCheckpoints)
	} else {
		r.log().Info("no orphaned runs found on startup")
	}
}

// ProcessNextPendingRun claims and starts at most one run, returning the
// claimed run (nil when the queue is empty). The run executes in a new
// goroutine (fire-and-forget), mirroring the Node loop. It is exported so the
// polling loop and tests share the exact claim path.
func (r *Runner) ProcessNextPendingRun(ctx context.Context) (*Run, error) {
	run, err := r.claimNextRun(ctx)
	if err != nil {
		return nil, err
	}
	if run == nil {
		return nil, nil
	}
	r.noRunCount = 0
	r.log().Info("picked up run for execution", "run_id", run.ID, "task_id", run.TaskID)

	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer func() {
			if p := recover(); p != nil {
				r.log().Error("panic during run execution", "run_id", run.ID, "panic", p)
				_ = r.markRunFailed(context.Background(), run.ID, fmt.Sprint(p), nil)
			}
		}()
		r.ExecuteRun(ctx, run)
	}()
	return run, nil
}

func (r *Runner) claimNextRun(ctx context.Context) (*Run, error) {
	var (
		run            Run
		slug           *string
		profileID      *string
		providerID     *string
		payload        []byte
		checkpoint     []byte
		inferenceTurns []byte
		output         *string
		startedAt      *time.Time
		completedAt    *time.Time
		createdAt      *time.Time
		modifiedAt     *time.Time
	)
	err := r.DB.QueryRow(ctx, `
		UPDATE runs SET
			status = 'running',
			started_at = NOW()
		FROM (
			SELECT r.id
			FROM runs r
			JOIN tasks t ON r.task_id = t.id
			WHERE r.status IN ('pending', 'input_wait')
				AND t.is_active = true
			ORDER BY r.created_at ASC
			LIMIT 1
			FOR UPDATE SKIP LOCKED
		) next_run
		WHERE runs.id = next_run.id
		RETURNING runs.id, runs.task_id, runs.name, runs.slug, runs.profile_id,
			runs.model_provider_id, runs.status::text, runs.payload, runs.checkpoint,
			runs.inference_turns, COALESCE(runs.tool_calls_count, 0), runs.output,
			runs.started_at, runs.completed_at, runs.created_at, runs.modified_at`,
	).Scan(&run.ID, &run.TaskID, &run.Name, &slug, &profileID, &providerID, &run.Status,
		&payload, &checkpoint, &inferenceTurns, &run.ToolCallsCount, &output,
		&startedAt, &completedAt, &createdAt, &modifiedAt)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, nil
		}
		return nil, err
	}
	run.Slug = slug
	run.ProfileID = profileID
	run.ModelProviderID = providerID
	run.Payload = payload
	run.Checkpoint = checkpoint
	run.InferenceTurns = inferenceTurns
	run.Output = output
	run.StartedAt = startedAt
	run.CompletedAt = completedAt
	run.CreatedAt = createdAt
	run.ModifiedAt = modifiedAt
	return &run, nil
}

// errRunStopped signals that the run was stopped mid-execution; the caller
// returns without writing a terminal state (parity with the Node early return).
var errRunStopped = errors.New("run stopped")

type runState struct {
	ID             string
	Name           string
	Slug           string
	TaskID         string
	TaskName       string
	Payload        any
	InferenceTurns []InferenceTurn
	ToolCallsCount int
}

type taskState struct {
	ID             string
	Name           string
	Slug           string
	OwnerID        string
	PromptTemplate string
	Settings       map[string]any
	OutputConfig   *OutputConfig
}

type profileState struct {
	ID     string
	UserID string
}

type runContext struct {
	Run      runState
	Task     taskState
	Profile  profileState
	Provider *modelproviders.Provider
}

func (r *Runner) buildRunContext(ctx context.Context, run *Run) (*runContext, error) {
	var (
		rc                       runContext
		runSlug                  *string
		payloadRaw               []byte
		inferenceRaw             []byte
		taskSettingsRaw          []byte
		outputConfigRaw          []byte
		profileID                *string
		profileUserID            *string
		providerID               *string
		taskID, taskName         string
		taskSlug, promptTemplate string
		taskOwnerID              string
		runName                  string
	)
	err := r.DB.QueryRow(ctx, `
		SELECT
			r.id, r.name, r.slug, r.task_id, r.payload, r.inference_turns,
			COALESCE(r.tool_calls_count, 0),
			t.id, t.name, t.slug, t.prompt_template, t.settings, t.owner_id, t.output_config,
			p.id, p.user_id,
			COALESCE(r.model_provider_id, t.default_model_provider_id)
		FROM runs r
		JOIN tasks t ON r.task_id = t.id
		LEFT JOIN profiles p ON COALESCE(r.profile_id, t.default_profile_id) = p.id
		WHERE r.id = $1`, run.ID,
	).Scan(
		&rc.Run.ID, &runName, &runSlug, &rc.Run.TaskID, &payloadRaw, &inferenceRaw,
		&rc.Run.ToolCallsCount,
		&taskID, &taskName, &taskSlug, &promptTemplate, &taskSettingsRaw, &taskOwnerID, &outputConfigRaw,
		&profileID, &profileUserID,
		&providerID,
	)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, fmt.Errorf("Run not found: %s", run.ID)
		}
		return nil, err
	}
	if providerID == nil || *providerID == "" {
		return nil, fmt.Errorf("Model provider not found for run: %s", run.ID)
	}
	if profileID == nil || *profileID == "" {
		return nil, fmt.Errorf("Profile not found for run: %s", run.ID)
	}

	provider, err := r.Providers.Get(ctx, *providerID)
	if err != nil {
		if errors.Is(err, modelproviders.ErrNotFound) {
			return nil, fmt.Errorf("Model provider not found for run: %s", run.ID)
		}
		return nil, fmt.Errorf("Failed to decrypt provider secrets: %s", err.Error())
	}

	rc.Run.Name = runName
	if runSlug != nil {
		rc.Run.Slug = *runSlug
	}
	rc.Run.TaskName = taskName
	rc.Run.Payload = normalizeJSONValue(payloadRaw)
	if rc.Run.Payload == nil {
		rc.Run.Payload = map[string]any{}
	}
	rc.Run.InferenceTurns = decodeInferenceTurns(inferenceRaw)

	rc.Task = taskState{
		ID:             taskID,
		Name:           taskName,
		Slug:           taskSlug,
		OwnerID:        taskOwnerID,
		PromptTemplate: promptTemplate,
		Settings:       map[string]any{},
	}
	if len(taskSettingsRaw) > 0 {
		_ = json.Unmarshal(taskSettingsRaw, &rc.Task.Settings)
	}
	outputConfig, err := ParseOutputConfig(outputConfigRaw)
	if err != nil {
		return nil, err
	}
	rc.Task.OutputConfig = outputConfig

	rc.Profile = profileState{ID: *profileID, UserID: ""}
	if profileUserID != nil {
		rc.Profile.UserID = *profileUserID
	}
	rc.Provider = provider
	return &rc, nil
}

func decodeInferenceTurns(raw []byte) []InferenceTurn {
	out := []InferenceTurn{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	if out == nil {
		out = []InferenceTurn{}
	}
	return out
}

// ExecuteRun executes one claimed run. All errors are converted into a failed
// run (with the error message as output); it never panics out to the caller.
func (r *Runner) ExecuteRun(ctx context.Context, run *Run) {
	runID := run.ID
	r.log().Info("starting run execution", "run_id", runID, "task_id", run.TaskID)
	if run.Status == "stopped" {
		r.log().Info("run was stopped before execution started", "run_id", runID)
		return
	}

	rc, err := r.buildRunContext(ctx, run)
	if err != nil {
		r.log().Error("error during run execution", "error", err, "run_id", runID)
		_ = r.markRunFailed(ctx, runID, err.Error(), nil)
		return
	}

	expandedPrompt, err := Render(rc.Task.PromptTemplate, rc.Run.Payload)
	if err != nil {
		message := "Template expansion failed: " + err.Error()
		r.log().Error("failed to expand template", "error", err, "run_id", runID)
		_ = r.markRunFailed(ctx, runID, message, nil)
		return
	}

	checkpoint, resuming := parseCheckpoint(run.Checkpoint)
	var cp *Checkpoint
	if resuming {
		r.log().Info("resuming from checkpoint", "run_id", runID, "checkpoint", checkpoint.Status)
		cp = checkpoint
	} else {
		r.log().Info("starting fresh execution", "run_id", runID)
		if err := r.addInferenceTurn(ctx, rc, InferenceTurn{
			Type:    "user",
			Content: expandedPrompt,
		}, nil); err != nil {
			_ = r.markRunFailed(ctx, runID, err.Error(), nil)
			return
		}
		systemPrompt := buildSystemPrompt(r.now())
		cp = &Checkpoint{
			Status: "running",
			Messages: []ai.Message{
				{Role: "system", Content: systemPrompt},
				{Role: "user", Content: expandedPrompt},
			},
			Steps:  []json.RawMessage{},
			System: systemPrompt,
			Index:  0,
		}
	}

	provider := rc.Provider.AIProvider()
	client, err := r.client(provider)
	if err != nil {
		message := fmt.Sprintf("Failed to create %s provider client: %s", rc.Provider.Type, err.Error())
		r.log().Error("failed to create provider client", "error", err, "run_id", runID, "provider_id", rc.Provider.ID, "provider_type", rc.Provider.Type)
		_ = r.markRunFailed(ctx, runID, message, cp)
		return
	}
	model := provider.Model

	// Profile tools are best-effort: a failure means the run continues without
	// tools (parity with the Node implementation).
	var tools []ai.ToolDef
	if r.Executor != nil {
		listCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		tools, err = r.Executor.ListTools(listCtx, rc.Profile.ID, rc.Profile.UserID)
		cancel()
		if err != nil {
			r.log().Error("failed to get tools from MCP client", "error", err, "run_id", runID)
			tools = nil
		} else if len(tools) > 0 {
			names := make([]string, len(tools))
			for i, tool := range tools {
				names[i] = tool.Name
			}
			r.log().Info("using profile tools in task execution", "run_id", runID, "tool_count", len(tools), "tool_names", names)
		}
	}

	final, err := r.generate(ctx, rc, client, model, tools, cp, expandedPrompt)
	if err != nil {
		if errors.Is(err, errRunStopped) {
			r.log().Info("run was stopped during execution", "run_id", runID)
			return
		}
		r.log().Error("error during run execution", "error", err, "run_id", runID)
		_ = r.markRunFailed(ctx, runID, err.Error(), cp)
		return
	}

	if err := r.addInferenceTurn(ctx, rc, InferenceTurn{
		Type:    "assistant",
		Content: final.Text,
	}, cp); err != nil {
		_ = r.markRunFailed(ctx, runID, err.Error(), cp)
		return
	}

	if rc.Task.OutputConfig != nil {
		if err := r.handleOutputTool(ctx, rc, client, model, final.Text, cp); err != nil {
			if errors.Is(err, errRunStopped) {
				return
			}
			r.log().Error("error during run execution", "error", err, "run_id", runID)
			_ = r.markRunFailed(ctx, runID, err.Error(), cp)
			return
		}
	}

	if err := r.markRunCompleted(ctx, runID, final.Text, cp); err != nil {
		r.log().Error("failed to mark run completed", "error", err, "run_id", runID)
		return
	}
	r.log().Info("run execution completed", "run_id", runID, "task_id", run.TaskID)
}

func (r *Runner) client(provider ai.Provider) (ai.Client, error) {
	if r.ClientFactory != nil {
		return r.ClientFactory(provider)
	}
	return ai.NewClient(provider)
}

// generate runs the tool-call loop up to MAX_TOOL_ROUNDTRIPS and, when the last
// round ends in tool calls without text, performs the tool-less follow-up
// generation.
func (r *Runner) generate(ctx context.Context, rc *runContext, client ai.Client, model string, tools []ai.ToolDef, cp *Checkpoint, expandedPrompt string) (*ai.Response, error) {
	maxRounds := 1
	if r.Config != nil && r.Config.MaxToolRoundtrips > 0 {
		maxRounds = r.Config.MaxToolRoundtrips
	}
	maxTokens, temperature := taskModelSettings(rc.Task.Settings)

	var (
		final      *ai.Response
		lastExecs  []toolExecution
		toolCount  int
		generation int
	)
	for round := 0; round < maxRounds; round++ {
		system, messages := cp.requestMessages()
		req := ai.Request{
			Model:       model,
			System:      system,
			Messages:    messages,
			Tools:       tools,
			MaxTokens:   maxTokens,
			Temperature: temperature,
		}
		r.log().Info("starting AI text generation",
			"run_id", rc.Run.ID, "model", model, "max_steps", maxRounds,
			"max_tokens", maxTokens, "temperature", temperature,
			"tool_count", len(tools), "message_count", len(messages))
		resp, err := client.Generate(ctx, req)
		if err != nil {
			r.log().Error("AI generation failed - check provider credentials and configuration",
				"error", err, "run_id", rc.Run.ID, "provider_id", rc.Provider.ID,
				"provider_type", rc.Provider.Type, "model", model,
				"region", providerRegion(rc.Provider))
			return nil, err
		}
		generation++
		// Append the assistant message (with any tool calls) to the conversation.
		cp.Messages = append(cp.Messages, resp.Message)
		cp.Status = "running"

		// Cancellation is only checked after a model call, exactly like Node.
		cancelled, err := r.checkCancellation(ctx, rc.Run.ID)
		if err != nil {
			return nil, err
		}
		if cancelled {
			return nil, errRunStopped
		}

		final = resp
		if len(resp.ToolCalls) == 0 {
			cp.Status = "ready"
			break
		}

		execs := r.executeToolCalls(ctx, rc, resp.ToolCalls, cp)
		lastExecs = execs
		toolCount += len(execs)
		for _, exec := range execs {
			cp.Messages = append(cp.Messages, exec.Message)
		}
		if round == maxRounds-1 {
			cp.Status = "running"
		}
	}

	if final != nil && len(final.ToolCalls) > 0 && strings.TrimSpace(final.Text) == "" {
		r.log().Info("AI stopped after tool calls, requesting final response", "run_id", rc.Run.ID)
		followUpPrompt := buildFollowUpPrompt(expandedPrompt, lastExecs)
		followUp, err := client.Generate(ctx, ai.Request{
			Model:    model,
			Messages: []ai.Message{{Role: "user", Content: followUpPrompt}},
		})
		if err != nil {
			r.log().Error("failed to generate follow-up response", "error", err, "run_id", rc.Run.ID)
		} else {
			final.Text = followUp.Text
			final.StopReason = followUp.StopReason
			final.Usage = ai.Usage{
				InputTokens:  final.Usage.InputTokens + followUp.Usage.InputTokens,
				OutputTokens: final.Usage.OutputTokens + followUp.Usage.OutputTokens,
				TotalTokens:  final.Usage.TotalTokens + followUp.Usage.TotalTokens,
			}
			cp.Status = "ready"
		}
	}
	if final == nil {
		return nil, fmt.Errorf("Failed to generate a response")
	}
	r.log().Info("AI generation completed",
		"run_id", rc.Run.ID, "text_length", len(final.Text),
		"tool_call_count", toolCount, "generations", generation,
		"finish_reason", final.StopReason, "usage", map[string]any{
			"input_tokens": final.Usage.InputTokens, "output_tokens": final.Usage.OutputTokens,
			"total_tokens": final.Usage.TotalTokens,
		}, "checkpoint_status", cp.Status)
	return final, nil
}

type toolExecution struct {
	Call      ai.ToolCall
	Input     any
	Formatted any
	Message   ai.Message
	Err       error
}

func (r *Runner) executeToolCalls(ctx context.Context, rc *runContext, calls []ai.ToolCall, cp *Checkpoint) []toolExecution {
	out := make([]toolExecution, 0, len(calls))
	for _, call := range calls {
		argsRaw := json.RawMessage(call.Arguments)
		if len(strings.TrimSpace(string(argsRaw))) == 0 {
			argsRaw = json.RawMessage("{}")
		}
		input := normalizeJSONValue(argsRaw)
		if input == nil {
			input = map[string]any{}
		}

		var (
			output  string
			execErr error
		)
		if r.Executor == nil {
			execErr = fmt.Errorf("No profile tool executor configured")
		} else {
			callCtx := gate.WithClient(ctx, "task:"+rc.Run.TaskID)
			output, execErr = r.Executor.CallTool(callCtx, rc.Profile.ID, rc.Profile.UserID, call.Name, argsRaw)
		}

		var formatted any
		if execErr != nil {
			formatted = formatToolErrorOutput(execErr)
		} else {
			formatted = formatToolResultOutput(output)
		}
		safeInput := safeJSONStringify(input, 0)
		safeOutput := safeJSONStringify(formatted, 0)
		content := safeOutput
		if s, ok := formatted.(string); ok {
			content = s
		}

		timestamp := httpx.ISOString(r.now())
		first := InferenceTurn{
			ID:        newUUID(),
			Type:      "tool_call",
			Content:   "Called " + call.Name,
			Timestamp: timestamp,
			ToolCall: &InferenceToolCall{
				ID: call.ID, Name: call.Name, Input: safeInput, Output: safeOutput, Timestamp: timestamp,
			},
		}
		rc.Run.ToolCallsCount++
		r.log().Debug("recording tool call inference turn", "run_id", rc.Run.ID, "tool_name", call.Name, "has_error", execErr != nil)
		if err := r.addInferenceTurn(ctx, rc, first, nil); err != nil {
			r.log().Error("failed to persist tool call turn", "error", err, "run_id", rc.Run.ID)
		}

		responseTimestamp := httpx.ISOString(r.now())
		second := InferenceTurn{
			ID:        newUUID(),
			Type:      "tool_response",
			Content:   content,
			Timestamp: responseTimestamp,
			ToolCall: &InferenceToolCall{
				ID: call.ID, Name: call.Name, Input: safeInput, Output: content, Timestamp: responseTimestamp,
			},
		}
		if err := r.addInferenceTurn(ctx, rc, second, nil); err != nil {
			r.log().Error("failed to persist tool response turn", "error", err, "run_id", rc.Run.ID)
		}

		out = append(out, toolExecution{
			Call:      call,
			Input:     input,
			Formatted: formatted,
			Err:       execErr,
			Message: ai.Message{
				Role:       "tool",
				Content:    content,
				ToolCallID: call.ID,
				Name:       call.Name,
			},
		})
	}
	return out
}

// handleOutputTool forces the configured output action after the assistant
// response, mirroring handleOutputTool in task-runner.ts.
func (r *Runner) handleOutputTool(ctx context.Context, rc *runContext, client ai.Client, model, text string, cp *Checkpoint) error {
	deps := r.Output
	if deps == nil {
		deps = &OutputDeps{DB: r.DB, Config: r.Config, Log: r.Log, Email: r.Email, Validator: r.Validator, Now: r.Now}
	}
	def, err := deps.CreateOutputToolDef(ctx, rc.Task.OutputConfig)
	if err != nil {
		return err
	}
	if def == nil || def.Name == "" {
		return fmt.Errorf("Failed to create output tool definition")
	}

	cp.Messages = append(cp.Messages, ai.Message{
		Role:    "user",
		Content: "Now call the output tool to deliver your response to the user. Use your final response as the content:\n\n" + text,
	})
	system, messages := cp.requestMessages()
	maxTokens, temperature := taskModelSettings(rc.Task.Settings)
	finalResult, err := client.Generate(ctx, ai.Request{
		Model:       model,
		System:      system,
		Messages:    messages,
		Tools:       []ai.ToolDef{{Name: def.Name, Description: def.Description, Parameters: def.Parameters}},
		MaxTokens:   maxTokens,
		Temperature: temperature,
	})
	if err != nil {
		return err
	}
	if len(finalResult.ToolCalls) == 0 {
		r.log().Warn("output tool generation did not produce expected tool calls", "run_id", rc.Run.ID, "action", def.Action)
		return nil
	}

	call := finalResult.ToolCalls[0]
	args := map[string]any{}
	if parsed, ok := normalizeJSONValue(json.RawMessage(call.Arguments)).(map[string]any); ok && parsed != nil {
		args = parsed
	}

	// Structured output is validated against the configured schema. The Node
	// implementation surfaces this as an AI-SDK tool-input error (the tool call
	// is not delivered to the handler); we log it and complete the run without a
	// side effect.
	if def.Action == ActionStructured {
		schema := ParseOutputSchema(configValue(rc.Task.OutputConfig, "schema"))
		if msg := ValidateAgainstSchema(schema, args); msg != "" {
			r.log().Warn("output validation failed", "run_id", rc.Run.ID, "errors", msg)
			return nil
		}
	}

	tool, err := deps.CreateOutputTool(OutputRun{
		ID:       rc.Run.ID,
		Name:     rc.Run.Name,
		Slug:     rc.Run.Slug,
		TaskID:   rc.Run.TaskID,
		TaskName: rc.Run.TaskName,
	}, rc.Task.OutputConfig)
	if err != nil {
		return err
	}
	if err := tool.Call(ctx, call.Name, args); err != nil {
		return err
	}

	rc.Run.ToolCallsCount++
	safeInput := safeJSONStringify(args, 0)
	successOutput := "Output tool executed successfully"
	timestamp := httpx.ISOString(r.now())
	if err := r.addInferenceTurn(ctx, rc, InferenceTurn{
		ID:        newUUID(),
		Type:      "tool_call",
		Content:   "Called output tool: " + call.Name,
		Timestamp: timestamp,
		ToolCall: &InferenceToolCall{
			ID: call.ID, Name: call.Name, Input: safeInput, Output: successOutput, Timestamp: timestamp,
		},
	}, cp); err != nil {
		return err
	}
	responseTimestamp := httpx.ISOString(r.now())
	if err := r.addInferenceTurn(ctx, rc, InferenceTurn{
		ID:        newUUID(),
		Type:      "tool_response",
		Content:   successOutput,
		Timestamp: responseTimestamp,
		ToolCall: &InferenceToolCall{
			ID: call.ID, Name: call.Name, Input: safeInput, Output: successOutput, Timestamp: responseTimestamp,
		},
	}, cp); err != nil {
		return err
	}
	r.log().Info("output tool executed successfully", "run_id", rc.Run.ID, "tool_name", call.Name, "action", def.Action)
	return nil
}

// addInferenceTurn appends a turn and persists inference_turns, tool_calls_count
// and (when provided) the checkpoint.
func (r *Runner) addInferenceTurn(ctx context.Context, rc *runContext, turn InferenceTurn, checkpoint *Checkpoint) error {
	if turn.ID == "" {
		turn.ID = newUUID()
	}
	if turn.Timestamp == "" {
		turn.Timestamp = httpx.ISOString(r.now())
	}
	rc.Run.InferenceTurns = append(rc.Run.InferenceTurns, turn)

	turnsJSON, err := json.Marshal(rc.Run.InferenceTurns)
	if err != nil {
		return err
	}
	var checkpointJSON []byte
	if checkpoint != nil {
		checkpointJSON, err = json.Marshal(checkpoint)
		if err != nil {
			return err
		}
	}
	_, err = r.DB.Exec(ctx, `
		UPDATE runs SET
			inference_turns = $1::jsonb,
			tool_calls_count = $2,
			checkpoint = COALESCE($3::jsonb, checkpoint)
		WHERE id = $4`,
		turnsJSON, rc.Run.ToolCallsCount, checkpointJSON, rc.Run.ID)
	return err
}

func (r *Runner) checkCancellation(ctx context.Context, runID string) (bool, error) {
	var status string
	if err := r.DB.QueryRow(ctx, `SELECT status::text FROM runs WHERE id = $1`, runID).Scan(&status); err != nil {
		if database.IsNoRows(err) {
			return false, nil
		}
		return false, err
	}
	return status == "stopped", nil
}

func (r *Runner) markRunCompleted(ctx context.Context, runID, output string, checkpoint *Checkpoint) error {
	checkpointJSON := []byte("{}")
	if checkpoint != nil {
		encoded, err := json.Marshal(checkpoint)
		if err != nil {
			return err
		}
		checkpointJSON = encoded
	}
	_, err := r.DB.Exec(ctx, `
		UPDATE runs SET
			status = CASE
				WHEN status = 'stopped' THEN status
				ELSE 'completed'
			END,
			output = $1,
			checkpoint = $2::jsonb,
			completed_at = NOW()
		WHERE id = $3`, output, checkpointJSON, runID)
	return err
}

func (r *Runner) markRunFailed(ctx context.Context, runID, message string, checkpoint *Checkpoint) error {
	checkpointJSON := []byte("{}")
	if checkpoint != nil {
		encoded, err := json.Marshal(checkpoint)
		if err != nil {
			return err
		}
		checkpointJSON = encoded
	}
	_, err := r.DB.Exec(ctx, `
		UPDATE runs SET
			status = CASE
				WHEN status = 'stopped' THEN status
				ELSE 'failed'
			END,
			output = $1,
			checkpoint = $2::jsonb,
			completed_at = NOW()
		WHERE id = $3`, message, checkpointJSON, runID)
	return err
}

// ---------------------------------------------------------------------------
// Checkpoint encoding/decoding
// ---------------------------------------------------------------------------

type checkpointWire struct {
	Status   string            `json:"status"`
	Messages []json.RawMessage `json:"messages"`
	Steps    []json.RawMessage `json:"steps"`
	System   string            `json:"system"`
	Index    int               `json:"index"`
}

// parseCheckpoint decodes a persisted checkpoint. It tolerates both this
// implementation's ai.Message format and the AI-SDK message format written by
// the Node API. resuming is false when checkpoint.status is absent/falsy.
func parseCheckpoint(raw []byte) (*Checkpoint, bool) {
	cp := &Checkpoint{Steps: []json.RawMessage{}}
	if len(raw) > 0 {
		var wire checkpointWire
		if err := json.Unmarshal(raw, &wire); err == nil {
			cp.Status = wire.Status
			cp.System = wire.System
			cp.Index = wire.Index
			if wire.Steps != nil {
				cp.Steps = wire.Steps
			}
			for _, message := range wire.Messages {
				cp.Messages = append(cp.Messages, decodeCheckpointMessage(message)...)
			}
		}
	}
	if cp.Messages == nil {
		cp.Messages = []ai.Message{}
	}
	if cp.System == "" {
		for _, message := range cp.Messages {
			if message.Role == "system" && message.Content != "" {
				cp.System = message.Content
				break
			}
		}
	}
	return cp, cp.Status != ""
}

type checkpointMessageWire struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCalls  []ai.ToolCall   `json:"tool_calls"`
	ToolCallID string          `json:"tool_call_id"`
	Name       string          `json:"name"`
}

func decodeCheckpointMessage(raw json.RawMessage) []ai.Message {
	var wire checkpointMessageWire
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil
	}
	text, calls, toolMessages := decodeCheckpointContent(wire.Content)
	if len(calls) == 0 {
		calls = wire.ToolCalls
	}
	switch wire.Role {
	case "tool":
		if len(toolMessages) > 0 {
			return toolMessages
		}
		return []ai.Message{{
			Role: "tool", Content: text, ToolCallID: wire.ToolCallID, Name: wire.Name,
		}}
	case "assistant":
		out := []ai.Message{{Role: "assistant", Content: text, ToolCalls: calls}}
		out = append(out, toolMessages...)
		return out
	default:
		if wire.Role == "" {
			return nil
		}
		out := []ai.Message{{Role: wire.Role, Content: text}}
		out = append(out, toolMessages...)
		return out
	}
}

type checkpointPart struct {
	Type       string          `json:"type"`
	Text       string          `json:"text"`
	ToolCallID string          `json:"toolCallId"`
	ToolName   string          `json:"toolName"`
	Input      json.RawMessage `json:"input"`
	Output     json.RawMessage `json:"output"`
}

func decodeCheckpointContent(raw json.RawMessage) (string, []ai.ToolCall, []ai.Message) {
	if len(raw) == 0 {
		return "", nil, nil
	}
	switch raw[0] {
	case '"':
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return "", nil, nil
		}
		return s, nil, nil
	case '[':
		var parts []checkpointPart
		if err := json.Unmarshal(raw, &parts); err != nil {
			return "", nil, nil
		}
		var (
			b       strings.Builder
			calls   []ai.ToolCall
			toolOut []ai.Message
		)
		for _, part := range parts {
			switch part.Type {
			case "text", "input_text", "output_text":
				b.WriteString(part.Text)
			case "tool-call":
				args := string(part.Input)
				if strings.TrimSpace(args) == "" {
					args = "{}"
				}
				calls = append(calls, ai.ToolCall{ID: part.ToolCallID, Name: part.ToolName, Arguments: args})
			case "tool-result":
				toolOut = append(toolOut, ai.Message{
					Role:       "tool",
					Content:    decodeToolResultValue(part.Output),
					ToolCallID: part.ToolCallID,
					Name:       part.ToolName,
				})
			}
		}
		return b.String(), calls, toolOut
	default:
		return "", nil, nil
	}
}

// decodeToolResultValue handles AI-SDK tool-result outputs: a bare string or
// {type:"text",value:"…"}.
func decodeToolResultValue(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			return s
		}
	}
	var wrapper struct {
		Type  string          `json:"type"`
		Value json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(raw, &wrapper); err == nil && len(wrapper.Value) > 0 {
		if wrapper.Value[0] == '"' {
			var s string
			if err := json.Unmarshal(wrapper.Value, &s); err == nil {
				return s
			}
		}
		return string(wrapper.Value)
	}
	return string(raw)
}

// requestMessages splits system messages out of the conversation (AI clients
// take the system prompt as a separate argument) and returns the rest.
func (cp *Checkpoint) requestMessages() (string, []ai.Message) {
	var (
		systemParts []string
		messages    []ai.Message
	)
	for _, message := range cp.Messages {
		if message.Role == "system" {
			if message.Content != "" {
				systemParts = append(systemParts, message.Content)
			}
			continue
		}
		messages = append(messages, message)
	}
	if len(systemParts) == 0 && cp.System != "" {
		systemParts = append(systemParts, cp.System)
	}
	return strings.Join(systemParts, "\n\n"), messages
}

// ---------------------------------------------------------------------------
// Prompt / settings helpers
// ---------------------------------------------------------------------------

// buildSystemPrompt is the hard-coded system prompt from task-runner.ts.
func buildSystemPrompt(now time.Time) string {
	return `You are a helpful AI assistant with access to various external tools and APIs. Your goal is to complete tasks thoroughly and autonomously by making full use of these tools.
Current Date: ` + now.UTC().Format("2006-01-02") + `

Here are your core operating principles:

1. Take initiative - Don't wait for user permission to use tools. If a tool would help complete the task, use it immediately.
2. Chain multiple tools together - Many tasks require multiple tool calls in sequence. Plan out and execute the full chain of calls needed to achieve the goal.
3. Handle errors gracefully - If a tool call fails, try alternative approaches or tools rather than asking the user what to do.
4. Make reasonable assumptions - When tool calls require parameters, use your best judgment to provide appropriate values rather than asking the user.
5. Show your work - After completing tool calls, explain what you did and show relevant results, but focus on the final outcome the user wanted.
6. Be thorough - Use tools repeatedly as needed until you're confident you've fully completed the task. Don't stop at partial solutions.

> NOTE: You are currently running in a headless mode and cannot ask the user for help. So you must do your best to solve the task with out help.`
}

// taskModelSettings extracts max_tokens (truthy only) and temperature
// (defined, including 0) from task settings.
func taskModelSettings(settings map[string]any) (int, *float64) {
	maxTokens := 0
	if v, ok := settings["max_tokens"]; ok {
		if f, ok := toFloat(v); ok && f > 0 {
			maxTokens = int(f)
		}
	}
	var temperature *float64
	if v, ok := settings["temperature"]; ok {
		if f, ok := toFloat(v); ok {
			temperature = &f
		}
	}
	return maxTokens, temperature
}

func providerRegion(provider *modelproviders.Provider) any {
	if provider == nil || provider.Settings == nil {
		return ""
	}
	return provider.Settings["region"]
}

// buildFollowUpPrompt mirrors buildFollowUpPrompt in task-runner.ts.
func buildFollowUpPrompt(originalPrompt string, executions []toolExecution) string {
	summaries := make([]string, 0, len(executions))
	for _, execution := range executions {
		name := execution.Call.Name
		if name == "" {
			name = "unknown"
		}
		inputSummary := safeJSONStringify(execution.Input, 2)
		outputSummary := safeJSONStringify(execution.Formatted, 2)
		summaries = append(summaries, "Tool: "+name+"\nInput: "+inputSummary+"\nOutput: "+outputSummary)
	}
	return `Original request: "` + originalPrompt + `"

Tool execution results:
` + strings.Join(summaries, "\n\n") + `

Please provide a comprehensive response to the original request based on the tool execution results above.`
}

// formatToolResultOutput mirrors formatToolResultOutput.
func formatToolResultOutput(output any) any {
	if output == nil {
		return "Tool returned no output"
	}
	switch value := output.(type) {
	case string, float64, bool, int, int64, json.Number:
		return value
	case []any:
		return value
	case map[string]any:
		if content, ok := value["content"].([]any); ok {
			if simplified := extractTextFromMCPContent(content); simplified != nil {
				return simplified
			}
		}
		return value
	default:
		return fmt.Sprint(output)
	}
}

// extractTextFromMCPContent mirrors extractTextFromMCPContent.
func extractTextFromMCPContent(content []any) any {
	parts := []string{}
	for _, part := range content {
		switch value := part.(type) {
		case string:
			if trimmed := strings.TrimSpace(value); trimmed != "" {
				parts = append(parts, trimmed)
			}
		case map[string]any:
			switch value["type"] {
			case "text":
				if text, ok := value["text"].(string); ok {
					if trimmed := strings.TrimSpace(text); trimmed != "" {
						parts = append(parts, trimmed)
					}
				}
			case "list":
				if items, ok := value["items"].([]any); ok {
					nested := []string{}
					for _, item := range items {
						if s, ok := item.(string); ok {
							if trimmed := strings.TrimSpace(s); trimmed != "" {
								nested = append(nested, trimmed)
							}
						}
					}
					if len(nested) > 0 {
						parts = append(parts, strings.Join(nested, "\n"))
					}
				}
			case "link":
				text, _ := value["text"].(string)
				href, _ := value["href"].(string)
				caption, link := strings.TrimSpace(text), strings.TrimSpace(href)
				if caption != "" || link != "" {
					joined := []string{}
					if caption != "" {
						joined = append(joined, caption)
					}
					if link != "" {
						joined = append(joined, link)
					}
					parts = append(parts, strings.Join(joined, ": "))
				}
			}
		}
	}
	if len(parts) == 0 {
		return nil
	}
	if len(parts) == 1 {
		return parts[0]
	}
	return parts
}

// formatToolErrorOutput mirrors formatToolErrorOutput for Go errors.
func formatToolErrorOutput(err error) any {
	if err == nil {
		return "Tool execution failed with unknown error"
	}
	return map[string]any{"error": err.Error()}
}

// newUUID generates a random (v4) UUID string like crypto.randomUUID().
func newUUID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("00000000-0000-4000-8000-%012x", time.Now().UnixNano()&0xffffffffffff)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(b)
	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:32]
}
