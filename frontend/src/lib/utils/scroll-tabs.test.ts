// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import { scrollTabsOnWheel } from "./scroll-tabs";

function wheelEvent(list: { scrollWidth: number; clientWidth: number; scrollLeft: number }, deltaY: number) {
  let prevented = false;
  return {
    event: {
      currentTarget: list,
      deltaY,
      preventDefault() {
        prevented = true;
      },
    },
    wasPrevented: () => prevented,
  };
}

test("a vertical wheel pans an overflowing tab strip", () => {
  const list = { scrollWidth: 800, clientWidth: 400, scrollLeft: 0 };
  const { event, wasPrevented } = wheelEvent(list, 60);

  scrollTabsOnWheel(event as WheelEvent);

  expect(list.scrollLeft).toBe(60);
  expect(wasPrevented()).toBe(true);
});

test("a tab strip that fits keeps the page wheel behavior", () => {
  const list = { scrollWidth: 400, clientWidth: 400, scrollLeft: 0 };
  const { event, wasPrevented } = wheelEvent(list, 60);

  scrollTabsOnWheel(event as WheelEvent);

  expect(list.scrollLeft).toBe(0);
  expect(wasPrevented()).toBe(false);
});
