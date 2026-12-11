// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { describe, expect, test } from "bun:test";
import type { MarketAccount, MarketLoginStatus } from "$lib/api/schemas.js";
import {
  classifyMarketInstallError,
  marketLoginEvent,
  planMarketInstall,
} from "./market-flow.js";

const account = (points: number, loggedIn = true): Pick<MarketAccount, "logged_in" | "points"> => ({
  logged_in: loggedIn,
  points,
});

describe("planMarketInstall", () => {
  test("free plugins install without a market account", () => {
    expect(planMarketInstall({ price_points: 0, owned: false }, null)).toEqual({ type: "install" });
    expect(planMarketInstall({ price_points: 0, owned: false }, account(0, false))).toEqual({
      type: "install",
    });
  });

  test("paid plugins require login before purchase", () => {
    expect(planMarketInstall({ price_points: 40, owned: false }, null)).toEqual({ type: "login" });
    expect(planMarketInstall({ price_points: 40, owned: false }, account(100, false))).toEqual({
      type: "login",
    });
  });

  test("owned plugins install even when the cached balance is low", () => {
    expect(planMarketInstall({ price_points: 40, owned: true }, account(0))).toEqual({
      type: "install",
    });
  });

  test("paid plugins with enough points proceed, otherwise prompt a top-up", () => {
    expect(planMarketInstall({ price_points: 40, owned: false }, account(100))).toEqual({
      type: "install",
    });
    expect(planMarketInstall({ price_points: 40, owned: false }, account(10))).toEqual({
      type: "insufficient",
      required: 40,
      balance: 10,
    });
  });
});

describe("classifyMarketInstallError", () => {
  test("maps auth and payment failures", () => {
    expect(classifyMarketInstallError({ response: { status: 401 } })).toEqual({
      type: "authExpired",
    });
    expect(classifyMarketInstallError({ response: { status: 428 } })).toEqual({
      type: "loginRequired",
    });
  });

  test("carries the balance detail of a 402 response", () => {
    expect(
      classifyMarketInstallError({
        response: { status: 402, data: { data: { balance: 10, required: 40 } } },
      })
    ).toEqual({ type: "insufficient", required: 40, balance: 10 });
    expect(classifyMarketInstallError({ response: { status: 402 } })).toEqual({
      type: "insufficient",
      required: undefined,
      balance: undefined,
    });
  });

  test("leaves other failures to the generic message", () => {
    expect(classifyMarketInstallError({ response: { status: 500 } })).toEqual({ type: "failed" });
    expect(classifyMarketInstallError(new Error("network"))).toEqual({ type: "failed" });
  });
});

describe("marketLoginEvent", () => {
  const status = (value: MarketLoginStatus["status"]): MarketLoginStatus => ({ status: value });

  test("keeps polling while pending", () => {
    expect(marketLoginEvent(status("pending"))).toEqual({ type: "poll" });
  });

  test("hands the account back once approved", () => {
    const info: MarketAccount = {
      logged_in: true,
      user_id: 42,
      login: "octocat",
      points: 50,
    };
    expect(marketLoginEvent({ status: "approved", account: info })).toEqual({
      type: "approved",
      account: info,
    });
  });

  test("stops on expiry, errors and idle sessions", () => {
    expect(marketLoginEvent(status("expired"))).toEqual({ type: "expired" });
    expect(marketLoginEvent({ status: "error", error: "boom" })).toEqual({
      type: "error",
      message: "boom",
    });
    expect(marketLoginEvent(status("idle"))).toEqual({ type: "idle" });
  });
});
