export function createCallbackSet<T>() {
  const set = new Set<{ fn: (args: T) => void }>();
  let snapshot: Array<{ fn: (args: T) => void }> | null = null;

  function add(callback: (args: T) => void) {
    const entry = { fn: callback };
    set.add(entry);
    snapshot = null;

    return () => {
      if (set.delete(entry)) {
        snapshot = null;
      }
    };
  }

  function call(args: T) {
    if (set.size === 0) return;
    if (!snapshot) {
      snapshot = Array.from(set);
    }
    const list = snapshot;
    for (let i = 0; i < list.length; i++) {
      list[i]!.fn(args);
    }
  }

  function clear() {
    set.clear();
    snapshot = null;
  }

  return { add, call, clear };
}
