import assert from "node:assert/strict";
import {
  RpcError,
  RpcErrorCode,
  Store,
  type RpcResultFromService,
} from "@gapp/client";
import type { Account, Deck, MatchServerEvent } from "./generated/app.js";
import { createClient, type MatchRpcEvent } from "./generated/preload.js";

const baseUrl = process.argv[2];
const userPrefix = process.argv[3] ?? "ts";
if (!baseUrl) {
  console.error("usage: node runner.js <baseUrl> [userPrefix]");
  process.exit(1);
}

let token: string | null = null;
let unauthCount = 0;

const client = createClient({
  url: `${baseUrl}/rpc`,
  timeoutMs: 5000,
  authToken: () => token,
  onUnauthorized: () => {
    unauthCount++;
  },
});

const storeErrors: string[] = [];
class ErrStore extends Store<null, RpcResultFromService<Account>> {
  reduceRpc(state: null, ev: RpcResultFromService<Account>): null {
    if (!ev.result.ok) {
      storeErrors.push(ev.result.error.name);
    }
    return state;
  }
}
client.register(new ErrStore(null));

const account = client.rpc.Account;
const decks = client.rpc.Decks;
const collection = client.rpc.Collection;
const league = client.rpc.League;
const sealed = client.rpc.Sealed;

// 0. Unauthenticated request before bootstrap rejected cleanly
await assert.rejects(
  () => decks.ListDecks({}),
  (err: unknown) => err instanceof RpcError && err.code === RpcErrorCode.UNAUTHENTICATED,
);
assert.equal(unauthCount, 1);

// 1. Bootstrap guest account with per-call timeout & skipAuth + custom correlation header
const boot = await account.Bootstrap(
  { deviceLabel: "e2e-web" },
  { timeoutMs: 4000, skipAuth: true, headers: { "X-Request-ID": "e2e-boot-1" } },
);
assert.equal(boot.isGuest, true);
assert.ok(boot.token.length > 0);
assert.equal(boot.profile?.ratingDelta, -2147483648);
assert.equal(boot.profile?.updatedAt, 9007199254740991);
assert.equal(boot.profile?.highScore, 9007199254740991);

// 2. Install Bearer token
token = boot.token;

// 3. Initial ListDecks empty
const initialList = await decks.ListDecks({});
assert.equal(initialList.decks.length, 0);

// 4-5. Invalid deck -> ValidateDeck + SaveDeck structured VALIDATION_ERROR with details
const badDeck: Deck = {
  id: "d-bad",
  name: "",
  description: "",
  conduit: "brass",
  cards: [{ cardId: "brass_bolt", count: 5 }],
};
const validation = await decks.ValidateDeck(badDeck);
assert.equal(validation.valid, false);
assert.ok((validation.error ?? "").length > 0);

let saveErrCode = "";
let saveErrField = "";
try {
  await decks.SaveDeck(badDeck);
  assert.fail("expected validation error");
} catch (err) {
  if (!(err instanceof RpcError)) throw err;
  saveErrCode = err.code;
  saveErrField = err.details["field"] ?? "";
}
assert.equal(saveErrCode, RpcErrorCode.VALIDATION_ERROR);
assert.equal(saveErrField, "name");

// 6. Save valid deck with Unicode, large payload (~48KB), optional omitted vs set, repeated cards
const largeDesc = "⚙︎".repeat(2000) + "A".repeat(40000);
const validDeck: Deck = {
  id: "d-1",
  name: "Éther & Brass ⚙︎ — 鋼鉄",
  description: largeDesc,
  conduit: "brass",
  secondaryConduit: undefined,
  elo: 1450,
  cards: [
    { cardId: "brass_bolt", count: 3 },
    { cardId: "frost_lance", count: 2 },
  ],
};
const saved1 = await decks.SaveDeck(validDeck);
assert.equal(saved1.deck?.name, validDeck.name);
assert.equal(saved1.deck?.description.length, largeDesc.length);
assert.equal(saved1.deck?.secondaryConduit, undefined);
assert.equal(saved1.deck?.elo, 1450);
assert.equal(saved1.updatedAt, 9007199254740991);

// 7. Retrieve saved deck
const list1 = await decks.ListDecks({});
assert.equal(list1.decks.length, 1);
assert.equal(list1.decks[0]?.deck?.id, "d-1");

// 8. Modify deck (now with secondaryConduit set)
const modifiedDeck: Deck = {
  ...validDeck,
  name: "Brass & Frost v2",
  description: "compact",
  secondaryConduit: "frost",
};
const saved2 = await decks.SaveDeck(modifiedDeck);
assert.equal(saved2.deck?.secondaryConduit, "frost");

// 9. Exercise BOTH branches of CraftRequest oneof (single card_id + batch CraftDeck map)
const afterSingle = await collection.Craft({ cardId: "frost_lance" });
assert.equal(afterSingle.scrap, 900);
assert.equal(afterSingle.collection["frost_lance"], 1);

const afterBatch = await collection.Craft({
  deck: {
    counts: { brass_bolt: 2, frost_lance: 1 },
    expectedCost: 300,
  },
});
assert.equal(afterBatch.scrap, 600);
assert.equal(afterBatch.collection["brass_bolt"], 4);
assert.equal(afterBatch.collection["frost_lance"], 2);
assert.equal(afterBatch.finishes["brass_bolt"]?.foil, 1);

// 10-11. Service-qualified dispatch on identical method name GetActive
const leagueRun = await league.GetActive({});
const sealedRun = await sealed.GetActive({});
assert.equal(leagueRun.runId, "league-42");
assert.equal(leagueRun.wins, 4294967295);
assert.equal(sealedRun.runId, "sealed-99");
assert.equal(sealedRun.poolCount, 6);

// 12-13. Upgrade guest account via Register and verify existing decks + profile retained
const username = `hero_${userPrefix}`;
const upgraded = await account.Register({
  username,
  password: "secret-password",
  deviceLabel: "e2e-web",
});
assert.equal(upgraded.isGuest, false);
assert.equal(upgraded.username, username);
token = upgraded.token;

const afterUpgradeDecks = await decks.ListDecks({});
assert.equal(afterUpgradeDecks.decks.length, 1);
assert.equal(afterUpgradeDecks.decks[0]?.deck?.name, "Brass & Frost v2");
assert.equal(upgraded.profile?.scrap, 600);

// 13b. Login with skipAuth: wrong password fails 401 WITHOUT incrementing unauthCount
const unauthBefore = unauthCount;
await assert.rejects(
  () =>
    account.Login(
      { username, password: "wrong", deviceLabel: "e2e-web" },
      { skipAuth: true },
    ),
  (err: unknown) => err instanceof RpcError && err.code === RpcErrorCode.UNAUTHENTICATED,
);
assert.equal(unauthCount, unauthBefore);

// 14-15. Logout revokes token -> subsequent authenticated call fails UNAUTHENTICATED + fires onUnauthorized
await account.Logout({});
await assert.rejects(
  () => decks.ListDecks({}),
  (err: unknown) => err instanceof RpcError && err.code === RpcErrorCode.UNAUTHENTICATED,
);
assert.equal(unauthCount, unauthBefore + 1);

// Re-login with skipAuth: true, then DeleteDeck & verify NOT_FOUND on second delete
const relogin = await account.Login(
  { username, password: "secret-password", deviceLabel: "e2e-web" },
  { skipAuth: true },
);
token = relogin.token;
await decks.DeleteDeck({ id: "d-1" });
await assert.rejects(
  () => decks.DeleteDeck({ id: "d-1" }),
  (err: unknown) => err instanceof RpcError && err.code === RpcErrorCode.NOT_FOUND,
);

// Extra edge cases:
// A. Per-call timeout -> TimeoutError reaches Store!
storeErrors.length = 0;
await assert.rejects(
  () => account.Slow({ delayMs: 400 }, { timeoutMs: 50 }),
  (err: unknown) => err instanceof Error && err.name === "TimeoutError",
);
assert.deepEqual(storeErrors, ["TimeoutError"]);

// B. Per-call cancellation -> AbortError suppressed from Store!
storeErrors.length = 0;
const ac = new AbortController();
const cancelTask = account.Slow({ delayMs: 400 }, { signal: ac.signal, timeoutMs: 5000 });
setTimeout(() => ac.abort(), 30);
await assert.rejects(
  () => cancelTask,
  (err: unknown) => err instanceof Error && err.name === "AbortError",
);
assert.deepEqual(storeErrors, []);

// C. Invalid protobuf request bytes -> 400 VALIDATION_ERROR
const badProtoRes = await fetch(`${baseUrl}/rpc/cards.Decks/SaveDeck`, {
  method: "POST",
  headers: {
    "Content-Type": "application/x-protobuf",
    Authorization: `Bearer ${token}`,
  },
  body: new Uint8Array([0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01]),
});
assert.equal(badProtoRes.status, 400);
const badProtoBody = (await badProtoRes.json()) as { code: string };
assert.equal(badProtoBody.code, "VALIDATION_ERROR");

// D. Generated streaming RPCs (bidi Connect + server-streaming Watch with empty 0-byte request)
// Unauthenticated upgrade MUST fail with 401 before switching protocols
const unauthWsRes = await fetch(`${baseUrl}/ws/cards.Match/Connect`);
assert.equal(unauthWsRes.status, 401);

const wsMessages: MatchServerEvent[] = [];
await new Promise<void>((resolve, reject) => {
  const timer = setTimeout(() => reject(new Error("WebSocket Connect E2E timed out")), 5000);
  const ws = client.streams.Match.Connect({
    reconnect: false,
    onOpen: () => {
      ws.send({ pingTs: 12345 });
      ws.send({ playCardId: "brass_bolt" });
    },
    onMessage: (msg) => {
      wsMessages.push(msg);
      if (wsMessages.length === 3) {
        clearTimeout(timer);
        ws.close();
        resolve();
      }
    },
    onError: (err) => {
      clearTimeout(timer);
      ws.close();
      reject(err);
    },
  });
  ws.connect();
});
assert.equal(wsMessages[0]?.pongTs, 1);
assert.equal(wsMessages[1]?.pongTs, 12345);
assert.equal(wsMessages[2]?.reward?.won, true);
assert.equal(wsMessages[2]?.reward?.profile?.scrap, 650);

// Stream Watch -> Store dispatch automatically (no onMessage callback required!)
class MatchWatchStore extends Store<number[], MatchRpcEvent> {
  reduceRpc(state: number[], ev: MatchRpcEvent): number[] {
    if (ev.method === "Watch" && ev.result.ok && ev.result.value.pongTs !== undefined) {
      return [...state, ev.result.value.pongTs];
    }
    return state;
  }
}
const watchStore = client.register(new MatchWatchStore([]));
await new Promise<void>((resolve, reject) => {
  const timer = setTimeout(() => reject(new Error("WebSocket Watch E2E timed out")), 5000);
  const unsub = watchStore.subscribe((pongs) => {
    if (pongs.length === 2) {
      clearTimeout(timer);
      unsub();
      sub.close();
      resolve();
    }
  });
  const sub = client.streams.Match.Watch({}, {
    reconnect: false,
    onError: (err) => {
      clearTimeout(timer);
      unsub();
      sub.close();
      reject(err);
    },
  });
  sub.connect();
});
assert.deepEqual(watchStore.getState(), [101, 202]);

// Canonical summary for cross-matrix equality assertion
console.log(
  JSON.stringify({
    saveErrCode,
    saveErrField,
    unicodeName: saved1.deck?.name,
    largeDescLen: saved1.deck?.description.length,
    secondaryAfterModify: saved2.deck?.secondaryConduit,
    scrapAfterCraft: afterBatch.scrap,
    brassCount: afterBatch.collection["brass_bolt"],
    frostCount: afterBatch.collection["frost_lance"],
    foilCount: afterBatch.finishes["brass_bolt"]?.foil,
    leagueRunId: leagueRun.runId,
    leagueWins: leagueRun.wins,
    sealedRunId: sealedRun.runId,
    sealedPool: sealedRun.poolCount,
    ratingDelta: boot.profile?.ratingDelta,
    updatedAt: saved1.updatedAt,
    highScore: boot.profile?.highScore,
    invalidProtoStatus: badProtoRes.status,
    invalidProtoCode: badProtoBody.code,
    timeoutReachedStore: true,
    cancelSuppressedFromStore: true,
  }),
);
