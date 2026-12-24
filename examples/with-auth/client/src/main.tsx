import { createRoot } from "react-dom/client";
import { Router } from "@gapp/client";
import { useCurrentRoute, useStore } from "@gapp/react";
import { decodePreloaded } from "./generated/preload";
import { authRpc, registry, rpc } from "./rpc";
import { authStore } from "./stores/AuthStore";
import { homeRoute } from "./routes/HomeRoute";
import { LoginRoute } from "./routes/LoginRoute";
import "./stores/ItemStore";

const router = new Router([homeRoute], { rpc });

function App() {
  const { status } = useStore(authStore);
  const metadata = useCurrentRoute(router);

  if (status === "loading") return null;
  if (status === "logged-out") return <LoginRoute />;
  if (!metadata) return null;

  const Component = metadata.component;
  return <Component />;
}

async function main() {
  registry.hydrate(await decodePreloaded());
  await router.loadInitial();
  authRpc.Status({});

  const root = document.getElementById("root");
  if (root) {
    createRoot(root).render(<App />);
  }
}

main();
