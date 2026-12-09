// Bun's test runner types are not part of the SvelteKit tsconfig.
// @ts-nocheck
import { expect, test } from "bun:test";
import { scrollTabsOnWheel } from "./scroll-tabs";

function wheelEvent(
  list: { scrollWidth: number; clientWidth: number; scrollLeft: number },
  deltaY: number,
  deltaMode = 0,
) {
  let prevented = false;
  return {
    event: {
      currentTarget: list,
      deltaY,
      deltaMode,
      preventDefault() {
        prevented = true;
      },
    },
    wasPrevented: () => prevented,
  };
}

test("a vertical pixel wheel pans an overflowing tab strip", () => {
  const list = { scrollWidth: 800, clientWidth: 400, scrollLeft: 0 };
  const { event, wasPrevented } = wheelEvent(list, 60);

  scrollTabsOnWheel(event as WheelEvent);

  expect(list.scrollLeft).toBe(60);
  expect(wasPrevented()).toBe(true);
});

test("line and page wheel modes are converted to pixels", () => {
  const lineList = { scrollWidth: 800, clientWidth: 400, scrollLeft: 0 };
  const line = wheelEvent(lineList, 3, 1);
  scrollTabsOnWheel(line.event as WheelEvent);
  expect(lineList.scrollLeft).toBe(120);
  expect(line.wasPrevented()).toBe(true);

  const pageList = { scrollWidth: 800, clientWidth: 400, scrollLeft: 0 };
  const page = wheelEvent(pageList, 1, 2);
  scrollTabsOnWheel(page.event as WheelEvent);
  expect(pageList.scrollLeft).toBe(400);
  expect(page.wasPrevented()).toBe(true);
});

test("the wheel is not swallowed at either end of the strip", () => {
  const atEnd = { scrollWidth: 800, clientWidth: 400, scrollLeft: 400 };
  const forward = wheelEvent(atEnd, 60);
  scrollTabsOnWheel(forward.event as WheelEvent);
  expect(atEnd.scrollLeft).toBe(400);
  expect(forward.wasPrevented()).toBe(false);

  const atStart = { scrollWidth: 800, clientWidth: 400, scrollLeft: 0 };
  const backward = wheelEvent(atStart, -60);
  scrollTabsOnWheel(backward.event as WheelEvent);
  expect(atStart.scrollLeft).toBe(0);
  expect(backward.wasPrevented()).toBe(false);
});

test("a tab strip that fits keeps the page wheel behavior", () => {
  const list = { scrollWidth: 400, clientWidth: 400, scrollLeft: 0 };
  const { event, wasPrevented } = wheelEvent(list, 60);

  scrollTabsOnWheel(event as WheelEvent);

  expect(list.scrollLeft).toBe(0);
  expect(wasPrevented()).toBe(false);
});

test("a sub-pixel overflow does not count as scrollable", () => {
  const list = { scrollWidth: 401, clientWidth: 400, scrollLeft: 0 };
  const { event, wasPrevented } = wheelEvent(list, 60);

  scrollTabsOnWheel(event as WheelEvent);

  expect(list.scrollLeft).toBe(0);
  expect(wasPrevented()).toBe(false);
});
