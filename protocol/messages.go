package protocol

import (
	"encoding/json"
	"time"
)

// Hardware is what an instance tells Batiyao about its machine at enrolment.
type Hardware struct {
	OS          string `json:"os"`   // linux, windows, darwin
	Arch        string `json:"arch"` // amd64, arm64
	GPUs        []GPU  `json:"gpus"`
	CPU         string `json:"cpu,omitempty"`
	MemoryMB    int64  `json:"memory_mb,omitempty"`
	Attestation []byte `json:"attestation,omitempty"` // TPM quote and EK certificate, when there is a TPM
}

// GPU is one graphics card.
type GPU struct {
	Vendor   string `json:"vendor"` // nvidia, amd, apple
	Model    string `json:"model"`
	MemoryMB int64  `json:"memory_mb"`
	UUID     string `json:"uuid,omitempty"`
}

// Tool is one tool kind an instance offers, with the model behind it.
type Tool struct {
	Kind  string `json:"kind"`
	Model string `json:"model"`
	// Name is the tool's id on this instance ("<server>/<MCP tool name>"),
	// what a task names; InputSchema is its MCP inputSchema, which Batiyao
	// checks against the kind.
	Name        string          `json:"name,omitempty"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
	// Languages, when set, are the only languages the tool serves (ISO
	// 639-1 codes, ISO 639-3 where there is none), and Batiyao sends it
	// only requests in one of them; ["*"] is any language (Tool Spec 1.20).
	Languages []string `json:"languages,omitempty"`
	// Template is the card of a template tool (kind template, Tool Spec
	// 1.7): its _meta batiyao/template, which Batiyao lists and reviews.
	Template json.RawMessage `json:"template,omitempty"`
	// Host is where the tool's work runs (_meta batiyao/host): "" or
	// "local" on this machine, "remote" on a server the supplier controls
	// elsewhere, "external:<provider>" at a third-party provider under the
	// supplier's own agreement with it. See ParseHost.
	Host string `json:"host,omitempty"`
	// Time and LongestS (Tool Spec 1.19) are what the tool says of how long
	// it usually takes and of the longest sound or video it takes: its
	// _meta batiyao/time and batiyao/longest_s, as written. One that can't
	// be read is left out, with a note (spec.ListingNotes).
	Time     json.RawMessage `json:"time,omitempty"`
	LongestS json.RawMessage `json:"longest_s,omitempty"`
	// Context (Tool Spec 1.23) is how many tokens a text tool says its model
	// reads at once: its _meta batiyao/context, as written, like Time.
	Context json.RawMessage `json:"context,omitempty"`
}

// EnrolStart is POST /api/v1/engine/enrol: an instance asks to be named.
type EnrolStart struct {
	EngineVersion string    `json:"engine_version"`
	ReleaseHash   string    `json:"release_hash"`
	KeyStore      string    `json:"key_store"`
	PublicKey     PublicKey `json:"public_key"`
	Hardware      Hardware  `json:"hardware"`
	Tools         []Tool    `json:"tools"`
}

// EnrolStartReply tells the host where to approve it, like a TV signing in.
type EnrolStartReply struct {
	EnrolID    string    `json:"enrol_id"`
	UserCode   string    `json:"user_code"`
	ApproveURL string    `json:"approve_url"`
	Interval   int       `json:"interval_seconds"`
	ExpiresAt  time.Time `json:"expires_at"`
}

// EnrolPoll is POST /api/v1/engine/enrol/poll, signed with the instance's keys
// so only the machine that started the enrolment can collect its name.
type EnrolPoll struct {
	EnrolID   string    `json:"enrol_id"`
	Timestamp int64     `json:"timestamp"`
	Signature Signature `json:"signature"`
}

// PollMessage is what an EnrolPoll signs.
func PollMessage(enrolID string, ts int64) []byte {
	b, _ := json.Marshal([]any{enrolID, ts})
	return b
}

// EnrolPollReply is pending, approved (with the certificate), denied or expired.
type EnrolPollReply struct {
	Status      string             `json:"status"`
	Certificate *SignedCertificate `json:"certificate,omitempty"`
	CA          *CAPublicKey       `json:"ca,omitempty"`
}

// Frames on an instance's connection (a WebSocket at
// /api/v1/engine/connect). Every frame is {"type": ..., ...}.
const (
	FrameChallenge = "challenge" // Batiyao → engine: a nonce to sign
	FrameHello     = "hello"     // engine → Batiyao: certificate and signed nonce
	FrameDrain     = "drain"     // engine → Batiyao: stopping; send nothing new, it finishes what it has
	FrameCancel    = "cancel"    // Batiyao → engine: the person cancelled this task; stop it
	FrameWelcome   = "welcome"   // Batiyao → engine: accepted
	FrameTask      = "task"      // Batiyao → engine: do this request
	FrameResult    = "result"    // engine → Batiyao: the result, signed
	FrameFailed    = "failed"    // engine → Batiyao: could not do it
	FramePurged    = "purged"    // engine → Batiyao: content for a task deleted
	FrameAck       = "ack"       // Batiyao → engine: result stored; purge now
	// FrameFile (Tool Spec 1.10): Batiyao → engine {id, tool, name} asks
	// for a file a tool's card names; engine → Batiyao {id, tool, name,
	// data, mime_type, sha256, signature} is the file, read from the
	// tool's MCP server, or {id, tool, name, error}. Batiyao checks the
	// size, type and hash against the card. A file is never a person's
	// content: it is the supplier's own (a cover, a preview).
	FrameFile = "file"
	FramePing = "ping"
	FramePong = "pong"
	// FrameNotes (PLATFORM_REQUIREMENTS §161.5): Batiyao → engine
	// {"type": "notes", "notes": [...]}, the machine's whole open list of
	// notes about its tools, after welcome and when it changes, only to an
	// engine whose hello says "notes": 1. The frame has only type and notes
	// at its top level, for good.
	FrameNotes = "notes"
	// FrameNoteState: engine → Batiyao {"type": "note_state", "id", "state":
	// "dismissed"}, the machine's owner dismissing a note on the machine.
	FrameNoteState = "note_state"
)

// Frame is one message on the connection.
type Frame struct {
	Type        string             `json:"type"`
	Nonce       string             `json:"nonce,omitempty"`
	Certificate *SignedCertificate `json:"certificate,omitempty"`
	Signature   *Signature         `json:"signature,omitempty"`
	Name        string             `json:"name,omitempty"`
	TaskID      string             `json:"task_id,omitempty"`
	Request     json.RawMessage    `json:"request,omitempty"` // a Tool Spec v1 request
	Result      json.RawMessage    `json:"result,omitempty"`  // a Tool Spec v1 result
	Files       []FileData         `json:"files,omitempty"`   // the result's files, in the order the result lists them
	Error       json.RawMessage    `json:"error,omitempty"`   // a Tool Spec v1 error
	Tools       []Tool             `json:"tools,omitempty"`
	Time        int64              `json:"time,omitempty"`
	// Spec is, on hello, the newest Tool Spec version the instance reads
	// ("1.1"). Absent means 1.0: Batiyao then sends it 1.0 requests.
	Spec string `json:"spec,omitempty"`
	// Capacity is, on hello, how many requests the instance takes at once.
	// Batiyao never sends more than the lower of it and MaxConcurrent of the
	// enrolled hardware; absent means 1.
	Capacity int `json:"capacity,omitempty"`
	// Protocol is, on hello, how the instance runs tasks: "mcp" (a task is
	// an MCP tools/call, a result the MCP CallToolResult).
	Protocol string `json:"protocol,omitempty"`
	// ReleaseHash is, on hello, the sha256 of the running executable
	// ("sha256:<hex>", as at enrolment). Batiyao takes only builds it signed
	// (protocol.ReleaseKey); it is the engine's own report.
	ReleaseHash string `json:"release_hash,omitempty"`
	// MaxCallBytes is, on hello, the largest task frame (files inline as
	// base64) this engine will take. Batiyao sends nothing larger. Absent:
	// 300 MB, or 1.2 GB from a build that reports 0.15.2 or later.
	MaxCallBytes int64 `json:"max_call_bytes,omitempty"`
	// Proof is, on task, a test run by Batiyao (PLATFORM_REQUIREMENTS
	// §162.8): Batiyao making one of its looks to see that a model really
	// makes it, never a person's request. It never counts against the
	// machine and is never charged; the engine runs it like any call (one
	// slot, cancellable, delivered before a stop, stopped at LimitS) and
	// says so in its log. Older engines ignore it and just run the call.
	Proof bool `json:"proof,omitempty"`
	// LimitS is, on task, when to stop it (Tool Spec 1.19): seconds from
	// handing the call to the tool. The engine then cancels the call and
	// answers TIMEOUT. Absent: 15 minutes, as before 1.19.
	LimitS int `json:"limit_s,omitempty"`
	// Running is, on hello, the ids of the tasks this engine still has from
	// a connection that broke (Tool Spec 1.19): still being made, or
	// finished and not acknowledged. Batiyao takes them back, and sends a
	// cancel for each it doesn't; the engine sends the finished ones again.
	// They hold their places in Capacity from the start.
	Running []string `json:"running,omitempty"`
	// KeepsS is, on hello, for how many seconds this engine goes on with its
	// tasks after the connection broke, and keeps their answers. Batiyao
	// waits for a task as long as it had been running by then, at least 2
	// minutes and at most this (900 counts for anything higher). Absent, or
	// less than 120: 2 minutes, as before.
	KeepsS int `json:"keeps_s,omitempty"`
	// ID, Tool, Data, MimeType and SHA256 are a file frame's: the
	// request's id, the tool's id on this instance, the file's bytes, its
	// type and its SHA-256 (lower-case hex). Name is the file's name.
	ID       string `json:"id,omitempty"`
	Tool     string `json:"tool,omitempty"`
	Data     []byte `json:"data,omitempty"`
	MimeType string `json:"mime_type,omitempty"`
	SHA256   string `json:"sha256,omitempty"`
	// Notes is 1 in a hello from an engine that reads notes, and the list
	// in a notes frame (§161.5), kept as it came.
	Notes json.RawMessage `json:"notes,omitempty"`
	// State is a note_state frame's: "dismissed".
	State string `json:"state,omitempty"`
	// Rejected, in an ack, is why Batiyao rejected the result it
	// acknowledges, as a code (§161.3 B: bad_signature, not_a_tool_result,
	// no_text, file_count, file_type, stem_missing, template_output).
	Rejected string `json:"rejected,omitempty"`
}

// FileData carries one result file's bytes on the connection.
type FileData struct {
	Name     string `json:"name"`
	MimeType string `json:"mime_type"`
	Data     []byte `json:"data"`
}

// ResultMessage is what an instance signs for a result: the task, the result
// JSON and every file's hash, so neither can be swapped.
func ResultMessage(taskID string, result json.RawMessage, fileHashes []string) []byte {
	// No files is an empty list on both sides, never null on one of them.
	if fileHashes == nil {
		fileHashes = []string{}
	}
	b, _ := json.Marshal([]any{taskID, json.RawMessage(result), fileHashes})
	return b
}

// FileMessage is what an instance signs for a file it sends: the request,
// the tool, the file's name and its hash.
func FileMessage(id, tool, name, sha256 string) []byte {
	b, _ := json.Marshal([]string{id, tool, name, sha256})
	return b
}

// MaxTask is the most a task frame (or a tools/call carrying it) may come to.
// The standard limits each file a person gives to 100 MB with no total per
// call, and the most files a capability takes is music.accompany's 8:
// 8 × 100 MB in base64 is about 1.07 GB, plus the rest of the call.
const MaxTask = 1200 << 20
