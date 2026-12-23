// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import { getStars } from "./get-stars";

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

test("getStars keeps the fallback when the request fails", async () => {
  const originalFetch = globalThis.fetch;
  globalThis.fetch = (async () => new Response("no", { status: 500 })) as typeof fetch;

  try {
    expect(await getStars({ owner: "uiautodev", repo: "uiautodev", fallback: 12 })).toBe(12);
  } finally {
    globalThis.fetch = originalFetch;
  }
});
