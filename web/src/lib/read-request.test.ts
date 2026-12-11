import { afterEach, describe, expect, it, vi } from "vitest";
import { fetchReadWithRetry } from "./read-request";

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe("fetchReadWithRetry", () => {
  it("retries a gateway failure and returns the successful response", async () => {
    vi.useFakeTimers();
    const fetchMock = vi.fn().mockResolvedValueOnce(new Response(null, { status: 502 })).mockResolvedValueOnce(new Response('{"ok":true}'));
    vi.stubGlobal("fetch", fetchMock);
    const result = fetchReadWithRetry("/api/me");
    await vi.runAllTimersAsync();
    expect((await result).status).toBe(200);
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it("does not retry a non-transient HTTP error", async () => {
    const fetchMock = vi.fn().mockResolvedValue(new Response(null, { status: 401 }));
    vi.stubGlobal("fetch", fetchMock);
    expect((await fetchReadWithRetry("/api/me")).status).toBe(401);
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("limits retries after a network failure", async () => {
    vi.useFakeTimers();
    const fetchMock = vi.fn().mockRejectedValue(new TypeError("network"));
    vi.stubGlobal("fetch", fetchMock);
    const result = fetchReadWithRetry("/api/me");
    const rejected = expect(result).rejects.toThrow("network");
    await vi.runAllTimersAsync();
    await rejected;
    expect(fetchMock).toHaveBeenCalledTimes(5);
  });

  it("stops waiting when the request is aborted", async () => {
    vi.useFakeTimers();
    const fetchMock = vi.fn().mockResolvedValue(new Response(null, { status: 503 }));
    vi.stubGlobal("fetch", fetchMock);
    const controller = new AbortController();
    const result = fetchReadWithRetry("/api/me", controller.signal);
    const rejected = expect(result).rejects.toBeDefined();
    await Promise.resolve();
    controller.abort();
    await rejected;
    await vi.runAllTimersAsync();
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });
});
