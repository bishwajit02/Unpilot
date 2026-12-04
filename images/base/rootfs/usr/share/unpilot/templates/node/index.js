// Unpilot Node template. Press Run (Ctrl+Enter) to execute this file.
import { createInterface } from "node:readline/promises";

const rl = createInterface({ input: process.stdin });
const lines = [];
for await (const line of rl) lines.push(line);

const nums = lines.join(" ").split(/\s+/).filter(Boolean).map(Number);
console.log(`read ${nums.length} numbers, sum = ${nums.reduce((a, b) => a + b, 0)}`);
