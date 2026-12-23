// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { beforeEach, expect, test } from "bun:test";
import { clearStarsCache, getStars } from "./get-stars";

beforeEach(() => {
  clearStarsCache();
});

test("getStars reads the star count from ungh.cc", async () => {
  const originalFetch = globalThis.fetch;
  let requested = "";
  globalThis.fetch = (async (input) => {
    requested = String(input);
    return new Response(JSON.stringify({ repo: { stars: 66 } }), { status: 200 });
  }) as typeof fetch;

  try {
    const stars = await getStars({ owner: "uiautodev", repo: "uiautodev" });
    expect(stars).toBe(66);
    expect(requested).toBe("https://ungh.cc/repos/uiautodev/uiautodev");
  } finally {
    globalThis.fetch = originalFetch;
  }
});

test("getStars returns undefined when the request fails", async () => {
  const originalFetch = globalThis.fetch;
  globalThis.fetch = (async () => new Response("no", { status: 500 })) as typeof fetch;

  try {
    expect(await getStars({ owner: "uiautodev", repo: "uiautodev" })).toBeUndefined();
  } finally {
    globalThis.fetch = originalFetch;
  }
});

test("getStars returns undefined when the network throws", async () => {
  const originalFetch = globalThis.fetch;
  globalThis.fetch = (async () => {
    throw new Error("offline");
  }) as typeof fetch;

  try {
    expect(await getStars({ owner: "uiautodev", repo: "uiautodev" })).toBeUndefined();
  } finally {
    globalThis.fetch = originalFetch;
  }
});

test("getStars caches results and dedupes concurrent requests", async () => {
  const originalFetch = globalThis.fetch;
  let calls = 0;
  globalThis.fetch = (async () => {
    calls++;
    await new Promise((resolve) => setTimeout(resolve, 5));
    return new Response(JSON.stringify({ repo: { stars: 42 } }), { status: 200 });
  }) as typeof fetch;

  try {
    const [first, second] = await Promise.all([
      getStars({ owner: "cache-owner", repo: "cache-repo" }),
      getStars({ owner: "cache-owner", repo: "cache-repo" }),
    ]);
    expect(first).toBe(42);
    expect(second).toBe(42);
    expect(calls).toBe(1);

    expect(await getStars({ owner: "cache-owner", repo: "cache-repo" })).toBe(42);
    expect(calls).toBe(1);
  } finally {
    globalThis.fetch = originalFetch;
  }
});

test("getStars aborts a hanging request after the timeout", async () => {
  const originalFetch = globalThis.fetch;
  globalThis.fetch = ((_input, init) =>
    new Promise((_resolve, reject) => {
      init.signal.addEventListener("abort", () => reject(init.signal.reason));
    })) as typeof fetch;

  try {
    const started = Date.now();
    expect(await getStars({ owner: "timeout-owner", repo: "timeout-repo", timeoutMs: 20 })).toBeUndefined();
    expect(Date.now() - started).toBeLessThan(1000);
  } finally {
    globalThis.fetch = originalFetch;
  }
});
