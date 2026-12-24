/** @internal Produces an unambiguous canonical dependency key for (method, request). */
export function canonicalRpcKey(method: string, request?: unknown): string {
  if (!request || typeof request !== "object") return method;
  const rec = request as Record<string, unknown>;
  const entries: Array<[string, string]> = [];
  for (const k of Object.keys(rec).sort()) {
    const v = rec[k];
    if (v === undefined || v === null || v === "" || v === 0 || v === false) {
      continue;
    }
    entries.push([k, String(v)]);
  }
  if (entries.length === 0) return method;
  return `${method}\0${JSON.stringify(entries)}`;
}

/** @internal Matches a canonical RPC key or method name against a qualified or short method name. */
export function matchesRpcMethod(keyOrMethod: string, target: string): boolean {
  const sep = keyOrMethod.indexOf("\0");
  const base = sep === -1 ? keyOrMethod : keyOrMethod.slice(0, sep);
  if (base === target) return true;
  const targetShort = target.includes("/")
    ? target.slice(target.lastIndexOf("/") + 1)
    : target;
  const baseShort = base.includes("/")
    ? base.slice(base.lastIndexOf("/") + 1)
    : base;
  return base === targetShort || (!target.includes("/") && baseShort === target);
}
