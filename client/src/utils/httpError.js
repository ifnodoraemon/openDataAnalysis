/**
 * Normalize an HTTP response body into a concise user-facing error message.
 * Prevents raw HTML error pages (e.g. 502/504 gateway responses) from leaking
 * into UI alerts or chat bubbles.
 */
export function formatHttpErrorText(body, status, fallback = "请求失败") {
  const raw = String(body || "").trim();
  if (!raw) {
    return status ? `${fallback} (HTTP ${status})` : fallback;
  }
  const lower = raw.toLowerCase();
  if (
    lower.startsWith("<!doctype") ||
    lower.startsWith("<html") ||
    /<html[\s>]/i.test(raw)
  ) {
    return status ? `${fallback} (HTTP ${status})` : fallback;
  }
  return raw.length > 300 ? `${raw.slice(0, 300)}...` : raw;
}
