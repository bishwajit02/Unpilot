// Payload shapes. Keep in sync with go/payloads.go (msgpack keys).
import type { Verdict } from "./generated";

export interface Limits {
  wall_ms?: number;
  cpu_ms?: number;
  mem_mb?: number;
  output_bytes?: number;
}

export interface Welcome {
  sandbox: string;
  workspace_root: string;
  limits: Limits;
  protocol: number;
}

export interface ProtoError {
  code: string;
  message: string;
  id?: number;
}

export interface Result<T = unknown> {
  id: number;
  ok: boolean;
  error?: string;
  data?: T;
}

export interface FSEntry {
  name: string;
  path: string;
  dir: boolean;
  size: number;
  mtime: number;
}

export interface FSChanged {
  path: string;
  kind: "create" | "write" | "remove" | "rename";
}

export interface SearchMatch {
  path: string;
  line: number;
  col: number;
  text: string;
}

export interface TermInfo {
  term_id: string;
  title: string;
  alive: boolean;
}

export interface RunStart {
  file: string;
  lang?: string;
  stdin?: Uint8Array;
  interactive?: boolean;
  args?: string[];
  limits?: Limits;
  profile?: "debug" | "release";
}

export interface TestCase {
  stdin: string;
  expected: string;
}

export interface RunExit {
  code: number;
  signal?: string;
  wall_ms: number;
  cpu_ms: number;
  max_rss_kb: number;
  verdict: Verdict;
  compile_ms?: number;
  cached?: boolean;
}

export interface CaseResult {
  verdict: Verdict;
  wall_ms: number;
  cpu_ms: number;
  max_rss_kb: number;
  stdout: string;
  stderr?: string;
  diff?: string;
}

export interface RunVerdicts {
  results: CaseResult[];
  compile_ms?: number;
  error?: string;
}
