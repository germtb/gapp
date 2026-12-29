import { createRoot } from "react-dom/client";
import { useCurrentRoute, useStore } from "@gapp/react";
import { authRpc, client } from "./client";
import { createRouter, hydrate } from "./generated/preload";
import { authStore } from "./stores/AuthStore";
import { homeRoute } from "./routes/HomeRoute";
import { LoginRoute } from "./routes/LoginRoute";
import "./stores/ItemStore";

const router = createRouter([homeRoute], { client });

function App() {
  const { status } = useStore(authStore);
  const metadata = useCurrentRoute(router);

  if (status === "loading") return null;
  if (status === "logged-out") return <LoginRoute />;
  if (!metadata) return null;

  const Component = metadata.component;
  return <Component />;
}

hydrate(client, router);
authRpc.Status({});

const root = document.getElementById("root");
if (root) {
  createRoot(root).render(<App />);
}
