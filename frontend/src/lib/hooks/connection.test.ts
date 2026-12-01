// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import { ConnectionController } from "./connection";

const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

// A transport that fails after its socket closed reports the drop through
// onDisconnect as well as rejecting connect(). That drop must not be treated as
// a healthy session, otherwise every attempt resets the backoff and a device
// that rejects the stream gets retried every base delay.
test("a failed attempt keeps backing off when it also reports a disconnect", async () => {
  let attempts = 0;
  const controller = new ConnectionController({
    baseDelay: 25,
    maxDelay: 400,
    connect: async (onDisconnect) => {
      attempts += 1;
      onDisconnect();
      throw new Error("stream rejected");
    },
  });

  controller.start();
  await sleep(300);
  controller.dispose();

  // With the reset bug the delay never grows, so a 25 ms base delay retries
  // well over ten times in 300 ms. Doubling instead gives 0/25/75/175, so a
  // loaded runner can only see fewer attempts, never more.
  expect(attempts).toBeGreaterThanOrEqual(2);
  expect(attempts).toBeLessThanOrEqual(6);
});

test("a healthy session resets the backoff when it drops", async () => {
  let attempts = 0;
  const disconnects: Array<() => void> = [];
  const controller = new ConnectionController({
    baseDelay: 40,
    maxDelay: 10000,
    healthyThreshold: 0,
    connect: async (onDisconnect) => {
      attempts += 1;
      disconnects.push(onDisconnect);
      return { dispose() {} };
    },
  });

  controller.start();
  await sleep(10);
  expect(attempts).toBe(1);

  // The session is healthy, so the drop resets the backoff instead of growing
  // it: the retry is scheduled at the base delay and happens within the window.
  disconnects[0]();
  await sleep(400);
  controller.dispose();

  expect(attempts).toBe(2);
});
