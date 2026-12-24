import type { Result } from "./result";

type MethodNames<T> = {
  [K in keyof T]: T[K] extends (...args: any[]) => any ? K : never;
}[keyof T] &
  string;

type RequestType<T> = T extends (req: infer R, ...rest: any[]) => any ? R : never;

type ResponseType<T> = T extends (req: any, ...rest: any[]) => Promise<infer R>
  ? R
  : never;

export type RpcRequestFromService<T, S extends string = string> = {
  [K in MethodNames<T>]: {
    service?: S;
    method: K;
    fullMethod?: string;
    request: RequestType<T[K]>;
  };
}[MethodNames<T>];

export type RpcResultFromService<T, S extends string = string> = {
  [K in MethodNames<T>]: {
    service?: S;
    method: K;
    fullMethod?: string;
    request: RequestType<T[K]>;
    result: Result<ResponseType<T[K]>, Error>;
  };
}[MethodNames<T>];
