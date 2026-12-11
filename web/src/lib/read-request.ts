/** Retry transient failures on read-only JSON requests during a cold start.
 * Never use this for writes: a failed response does not prove a write failed.
 */
export async function fetchReadWithRetry(url: string, signal?: AbortSignal): Promise<Response> {
  const delays = [600, 1200, 2400, 4800];
  for (let attempt = 0; ; attempt++) {
    try {
      const response = await fetch(url, { credentials: "same-origin", signal, headers: { accept: "application/json" } });
      if (![502, 503, 504].includes(response.status) || attempt === delays.length) return response;
      // Do not keep the failed response's body around while waiting to retry.
      void response.body?.cancel().catch(() => {});
    } catch (error) {
      if (signal?.aborted || !(error instanceof TypeError) || attempt === delays.length) throw error;
    }
    await wait(delays[attempt], signal);
  }
}

function wait(ms: number, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) {
      reject(signal.reason);
      return;
    }
    const onAbort = () => {
      clearTimeout(timer);
      reject(signal?.reason);
    };
    const timer = setTimeout(() => {
      signal?.removeEventListener("abort", onAbort);
      resolve();
    }, ms);
    signal?.addEventListener("abort", onAbort, { once: true });
  });
}
