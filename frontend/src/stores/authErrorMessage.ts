/**
 * The message to show for a failed login or signup. Reads RFC 7807 Problem
 * Details, nested under `error` or not, and treats blank strings as missing.
 */
export function authErrorMessage(err: unknown, fallback: string): string {
  const axiosError = err as { response?: { data?: { error?: { detail?: string; title?: string } | string; detail?: string; title?: string } }; message?: string };
  const data = axiosError.response?.data;
  const errorObj = (typeof data?.error === 'object' ? data.error : data) as { detail?: string; title?: string } | undefined;
  const message =
    (typeof errorObj?.detail === 'string' && errorObj.detail.trim()) ||
    (typeof errorObj?.title === 'string' && errorObj.title.trim()) ||
    (typeof data?.error === 'string' && data.error.trim()) ||
    (typeof axiosError.message === 'string' && axiosError.message.trim()) ||
    fallback;
  // Defensive: always a string.
  return typeof message === 'string' ? message : JSON.stringify(message);
}
