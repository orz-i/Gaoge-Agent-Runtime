import { setTimeout as sleep } from "node:timers/promises";
import { run } from "./release-command.mjs";

const retryDelays = [1_000, 2_000, 4_000];
const transientNetworkFailure = /(?:failed to connect|connection refused|connection reset by peer|i\/o timeout|context deadline exceeded|TLS handshake timeout|unexpected EOF|network is unreachable|temporary failure in name resolution|server misbehaving|no such host)/iu;
const transientHTTPFailure = /\b(?:429 Too Many Requests|500 Internal Server Error|502 Bad Gateway|503 Service Unavailable|504 Gateway Timeout)\b/iu;
const permanentIntegrityFailure = /(?:SECURITY ERROR|checksum mismatch|does not match go\.sum)/iu;
const permanentVersionFailure = /(?:unknown revision|unknown module|malformed module path|module declares its path as|invalid pseudo-version)/iu;

export async function runPublishedGoCommand(command, args, cwd, env = process.env, capture = false, {
  runCommand = run,
  wait = sleep,
  onRetry = (_error, { attempt, delayMs, maxAttempts }) => {
    console.warn(`Transient Go module fetch failure; retrying in ${delayMs}ms (attempt ${attempt}/${maxAttempts})`);
  },
} = {}) {
  for (let attempt = 0; ; attempt++) {
    try {
      return runCommand(command, args, cwd, env, capture);
    } catch (error) {
      const delayMs = retryDelays[attempt];
      if (delayMs === undefined || !isTransientGoFetchFailure(error)) throw error;
      onRetry(error, { attempt: attempt + 1, delayMs, maxAttempts: retryDelays.length + 1 });
      await wait(delayMs);
    }
  }
}

function isTransientGoFetchFailure(error) {
  const message = error instanceof Error ? error.message : String(error);
  const hasNetworkFailure = transientNetworkFailure.test(message);
  const sumDBLookup404 = /https:\/\/sum\.golang\.org\/lookup\//iu.test(message)
    && /\b404 Not Found\b/iu.test(message)
    && /\bgit fetch\b/iu.test(message)
    && hasNetworkFailure;

  if (permanentIntegrityFailure.test(message) || permanentVersionFailure.test(message)) return false;
  if (/\binvalid version\b/iu.test(message)) return sumDBLookup404;
  return hasNetworkFailure || transientHTTPFailure.test(message);
}
