// The server's own explanation (RFC 7807 detail), if it sent one.
export function getServerErrorDetail(err: unknown): string | undefined {
  const e = err as { response?: { data?: { error?: { detail?: unknown } } } };
  const detail = e?.response?.data?.error?.detail;
  return typeof detail === 'string' && detail.length > 0 ? detail : undefined;
}

// Surface a useful error message from an axios-thrown API error.
// Priority: server-provided RFC 7807 detail → axios message → fallback.
export function getApiErrorMessage(err: unknown, fallback: string): string {
  const detail = getServerErrorDetail(err);
  if (detail) return detail;
  const message = (err as { message?: unknown })?.message;
  if (typeof message === 'string' && message.length > 0) return message;
  return fallback;
}
