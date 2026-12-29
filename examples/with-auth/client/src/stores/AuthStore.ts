import { Store, type RpcResultFromService } from "@gapp/client";
import type { AuthClientImpl } from "siauth-ts";
import { authRegistry } from "../client";

type AuthRpcResult = RpcResultFromService<AuthClientImpl>;

type AuthState = {
  status: "loading" | "logged-in" | "logged-out";
  username: string | null;
};

class AuthStore extends Store<AuthState, AuthRpcResult> {
  reduceRpc(state: AuthState, event: AuthRpcResult): AuthState {
    if (event.method === "Status" && event.result.ok) {
      const { isAuthenticated, username } = event.result.value;
      return {
        status: isAuthenticated ? "logged-in" : "logged-out",
        username: isAuthenticated ? username : null,
      };
    }
    if (event.method === "Logout" && event.result.ok) {
      return { status: "logged-out", username: null };
    }
    return state;
  }
}

export const authStore = authRegistry.register(
  new AuthStore({ status: "loading", username: null }),
);
