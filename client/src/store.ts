import { createCallbackSet } from "./callbackSet";

export type DecodedRpc = {
  method: string;
  request: unknown;
  response: unknown;
};

type ServiceNameOf<E> = [E] extends [{ service?: infer S extends string }]
  ? string extends S
    ? string
    : S
  : string;

function shortMethodName(method: string): string {
  const slash = method.lastIndexOf("/");
  return slash !== -1 ? method.slice(slash + 1) : method;
}

function eventMethodName(event: unknown): string | undefined {
  if (typeof event !== "object" || event === null) return undefined;
  const e = event as { method?: unknown; fullMethod?: unknown };
  if (typeof e.method === "string" && e.method.length > 0) return shortMethodName(e.method);
  if (typeof e.fullMethod === "string" && e.fullMethod.length > 0) return shortMethodName(e.fullMethod);
  return undefined;
}

export abstract class Store<
  State,
  RpcResult = unknown,
  Action = never,
  RpcRequest = unknown,
> {
  readonly service?: ServiceNameOf<RpcResult>;
  protected state: State;
  private listeners = createCallbackSet<State>();
  private pendingCounts = new Map<string, number>();

  constructor(initialState: State, service?: ServiceNameOf<RpcResult>) {
    this.state = initialState;
    if (service !== undefined) {
      this.service = service;
    }
  }

  private matchesService(event: unknown): boolean {
    if (!this.service) return true;
    if (typeof event !== "object" || event === null) return false;
    const e = event as { service?: string; fullMethod?: string };
    if (e.service !== undefined) return e.service === this.service;
    if (e.fullMethod !== undefined) return e.fullMethod.startsWith(this.service + "/");
    return false;
  }

  private adjustPending(event: unknown, delta: 1 | -1): boolean {
    const key = eventMethodName(event);
    if (!key) return false;
    const prev = this.pendingCounts.get(key) ?? 0;
    const next = Math.max(0, prev + delta);
    if (next === 0) {
      this.pendingCounts.delete(key);
    } else {
      this.pendingCounts.set(key, next);
    }
    return (prev > 0) !== (next > 0);
  }

  getState = (): State => this.state;

  /** Returns true while any RPC (or a specific RPC method) on this store is in flight. */
  isLoading = (method?: string): boolean => {
    if (method === undefined) return this.pendingCounts.size > 0;
    return (this.pendingCounts.get(shortMethodName(method)) ?? 0) > 0;
  };

  protected setState(newState: State, forceNotify = false): void {
    const changed = !Object.is(newState, this.state);
    if (!changed && !forceNotify) return;
    this.state = newState;
    this.listeners.call(this.state);
  }

  subscribe = (callback: (newState: State) => void): (() => void) => {
    return this.listeners.add(callback);
  };

  dispatch(action: Action): void {
    this.setState(this.reduceAction(this.state, action));
  }

  /** @internal */
  applyRpc(event: RpcResult): void {
    if (!this.matchesService(event)) return;
    const loadingFlipped = this.adjustPending(event, -1);
    this.setState(this.reduceRpc(this.state, event), loadingFlipped);
  }

  /** @internal */
  applyRpcBatch(events: RpcResult[]): void {
    let next = this.state;
    let matched = false;
    for (let i = 0; i < events.length; i++) {
      const ev = events[i]!;
      if (!this.matchesService(ev)) continue;
      matched = true;
      next = this.reduceRpc(next, ev);
    }
    if (matched) this.setState(next);
  }

  /** @internal */
  applySendRpc(event: RpcRequest): void {
    if (!this.matchesService(event)) return;
    const loadingFlipped = this.adjustPending(event, 1);
    this.setState(this.reduceSendRpc(this.state, event), loadingFlipped);
  }

  /** @internal */
  applyCancelRpc(event: RpcRequest): void {
    if (!this.matchesService(event)) return;
    const loadingFlipped = this.adjustPending(event, -1);
    this.setState(this.reduceCancelRpc(this.state, event), loadingFlipped);
  }

  /** @internal */
  applyDropRpc(event: RpcRequest): void {
    if (!this.matchesService(event)) return;
    if (this.adjustPending(event, -1)) {
      this.listeners.call(this.state);
    }
  }

  reduceRpc(state: State, _event: RpcResult): State {
    return state;
  }

  reduceSendRpc(state: State, _event: RpcRequest): State {
    return state;
  }

  reduceCancelRpc(state: State, _event: RpcRequest): State {
    return state;
  }

  reduceAction(state: State, _action: Action): State {
    return state;
  }
}
