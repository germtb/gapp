import { createRpcProxy, createRpcTransport, StoreRegistry } from "@gapp/client";
import { AuthClientImpl } from "siauth-ts";
import { createClient } from "./generated/preload";

// App RPCs → /rpc
export const client = createClient({ url: "/rpc" });

// External siauth RPCs → /rpc/auth/<Method>
export const authRegistry = new StoreRegistry();
export const authRpc = createRpcProxy(
  new AuthClientImpl(createRpcTransport({ url: "/rpc/auth" })),
  { registry: authRegistry },
);
