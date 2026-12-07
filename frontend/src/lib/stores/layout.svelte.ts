import { nextLayoutDirection, readLayoutDirection, writeLayoutDirection, type LayoutDirection } from "./layout";

const LAYOUT_KEY = "uiautodev-device-layout";

export function createLayoutStore(key: string) {
  let value = $state<LayoutDirection>(readLayoutDirection(key));

  function set(next: LayoutDirection) {
    value = next;
    writeLayoutDirection(key, next);
  }

  return {
    get value(): LayoutDirection {
      return value;
    },
    set,
    toggle() {
      set(nextLayoutDirection(value));
    },
  };
}

export const layoutStore = createLayoutStore(LAYOUT_KEY);

export function toggleLayout() {
  layoutStore.toggle();
}
