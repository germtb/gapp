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
  protected state: State;
  private listeners = createCallbackSet<State>();

  constructor(initialState: State) {
    this.state = initialState;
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
    this.setState(this.reduceRpc(this.state, event));
  }

  /** @internal */
  applyRpcBatch(events: RpcResult[]): void {
    let next = this.state;
    for (let i = 0; i < events.length; i++) {
      next = this.reduceRpc(next, events[i]!);
    }
    this.setState(next);
  }

  /** @internal */
  applySendRpc(event: RpcRequest): void {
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
