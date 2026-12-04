package protocol

// Payload types shared by agent and gateway. Field names are the msgpack
// keys the TypeScript client uses (see ts/src/payloads.ts).

type Hello struct {
	Client   string `msgpack:"client"`
	Protocol int    `msgpack:"protocol"`
}

// AgentAuth is sent by the gateway (never the browser) as the first frame
// on each agent stream.
type AgentAuth struct {
	Token     string `msgpack:"token"`
	SessionID string `msgpack:"session_id"`
	UserID    string `msgpack:"user_id"`
}

type Limits struct {
	WallMs      int `msgpack:"wall_ms,omitempty"`
	CPUMs       int `msgpack:"cpu_ms,omitempty"`
	MemMB       int `msgpack:"mem_mb,omitempty"`
	OutputBytes int `msgpack:"output_bytes,omitempty"`
}

type Welcome struct {
	Sandbox       string `msgpack:"sandbox"`
	WorkspaceRoot string `msgpack:"workspace_root"`
	Limits        Limits `msgpack:"limits"`
	Protocol      int    `msgpack:"protocol"`
}

type Error struct {
	Code    string `msgpack:"code"`
	Message string `msgpack:"message"`
	ID      uint32 `msgpack:"id,omitempty"`
}

type Port struct {
	Port int `msgpack:"port"`
}

// FSRequest is the union of all fs.* request payloads.
type FSRequest struct {
	ID        uint32 `msgpack:"id"`
	Path      string `msgpack:"path,omitempty"`
	From      string `msgpack:"from,omitempty"`
	To        string `msgpack:"to,omitempty"`
	Content   []byte `msgpack:"content,omitempty"`
	Recursive bool   `msgpack:"recursive,omitempty"`
	Query     string `msgpack:"query,omitempty"`
	Regex     bool   `msgpack:"regex,omitempty"`
	Glob      string `msgpack:"glob,omitempty"`
}

// Result answers fs.* requests (fs.result) and control requests
// (control.result).
type Result struct {
	ID    uint32 `msgpack:"id"`
	OK    bool   `msgpack:"ok"`
	Error string `msgpack:"error,omitempty"`
	Data  any    `msgpack:"data,omitempty"`
}

type FSEntry struct {
	Name  string `msgpack:"name"`
	Path  string `msgpack:"path"`
	Dir   bool   `msgpack:"dir"`
	Size  int64  `msgpack:"size"`
	Mtime int64  `msgpack:"mtime"`
}

type FSChanged struct {
	Path string `msgpack:"path"`
	Kind string `msgpack:"kind"`
}

type SearchMatch struct {
	Path string `msgpack:"path"`
	Line int    `msgpack:"line"`
	Col  int    `msgpack:"col"`
	Text string `msgpack:"text"`
}

type TermOpen struct {
	Cols  uint16 `msgpack:"cols"`
	Rows  uint16 `msgpack:"rows"`
	Shell string `msgpack:"shell,omitempty"`
}

type TermOpened struct {
	TermID string `msgpack:"term_id"`
}

type TermResize struct {
	Cols uint16 `msgpack:"cols"`
	Rows uint16 `msgpack:"rows"`
}

type TermExit struct {
	Code int `msgpack:"code"`
}

type TermAttach struct {
	TermID  string `msgpack:"term_id"`
	LastSeq uint32 `msgpack:"last_seq"`
	Cols    uint16 `msgpack:"cols,omitempty"`
	Rows    uint16 `msgpack:"rows,omitempty"`
}

type TermAck struct {
	Seq uint32 `msgpack:"seq"`
}

type TermInfo struct {
	TermID string `msgpack:"term_id"`
	Title  string `msgpack:"title"`
	Alive  bool   `msgpack:"alive"`
}

type ControlRequest struct {
	ID uint32 `msgpack:"id"`
}

type RunStart struct {
	File    string   `msgpack:"file"`
	Lang    string   `msgpack:"lang,omitempty"`
	Stdin       []byte   `msgpack:"stdin,omitempty"`
	Interactive bool     `msgpack:"interactive,omitempty"`
	Args    []string `msgpack:"args,omitempty"`
	Limits  Limits   `msgpack:"limits,omitempty"`
	Profile string   `msgpack:"profile,omitempty"`
}

type TestCase struct {
	Stdin    string `msgpack:"stdin"`
	Expected string `msgpack:"expected"`
}

type RunBatch struct {
	File    string     `msgpack:"file"`
	Lang    string     `msgpack:"lang,omitempty"`
	Cases   []TestCase `msgpack:"cases"`
	Limits  Limits     `msgpack:"limits,omitempty"`
	Profile string     `msgpack:"profile,omitempty"`
}

type RunPhase struct {
	Phase   string `msgpack:"phase"`
	Command string `msgpack:"command"`
}

type RunExit struct {
	Code      int    `msgpack:"code"`
	Signal    string `msgpack:"signal,omitempty"`
	WallMs    int64  `msgpack:"wall_ms"`
	CPUMs     int64  `msgpack:"cpu_ms"`
	MaxRSSKB  int64  `msgpack:"max_rss_kb"`
	Verdict   string `msgpack:"verdict"`
	CompileMs int64  `msgpack:"compile_ms,omitempty"`
	Cached    bool   `msgpack:"cached,omitempty"`
}

type CaseResult struct {
	Verdict  string `msgpack:"verdict"`
	WallMs   int64  `msgpack:"wall_ms"`
	CPUMs    int64  `msgpack:"cpu_ms"`
	MaxRSSKB int64  `msgpack:"max_rss_kb"`
	Stdout   string `msgpack:"stdout"`
	Stderr   string `msgpack:"stderr,omitempty"`
	Diff     string `msgpack:"diff,omitempty"`
}

type RunVerdicts struct {
	Results   []CaseResult `msgpack:"results"`
	CompileMs int64        `msgpack:"compile_ms,omitempty"`
	Error     string       `msgpack:"error,omitempty"`
}
