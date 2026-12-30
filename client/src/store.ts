import { createCallbackSet } from "./callbackSet";

export type DecodedRpc = {
  method: string;
  request: unknown;
  response: unknown;
};

export abstract class Store<
  State,
  RpcResult = unknown,
  Action = never,
  RpcRequest = unknown,
> {
  readonly service?: string;
  protected state: State;
  private listeners = createCallbackSet<State>();

  constructor(initialState: State, service?: string) {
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

  getState = (): State => this.state;

  protected setState(newState: State): void {
    if (Object.is(newState, this.state)) return;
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
    this.setState(this.reduceRpc(this.state, event));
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
    this.setState(this.reduceSendRpc(this.state, event));
  }

  reduceRpc(state: State, _event: RpcResult): State {
    return state;
  }

  reduceSendRpc(state: State, _event: RpcRequest): State {
    return state;
  }

  reduceAction(state: State, _action: Action): State {
    return state;
  }
}
