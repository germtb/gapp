import Foundation
#if canImport(FoundationNetworking)
import FoundationNetworking
#endif
import Gapp
import SwiftProtobuf

func fail(_ msg: String) -> Never {
    fputs("E2E Swift failure: \(msg)\n", stderr)
    exit(1)
}

func expect(_ cond: Bool, _ msg: String) {
    if !cond { fail(msg) }
}

final class TokenBox: @unchecked Sendable {
    private let lock = NSLock()
    var token: String?
    var unauthCount = 0

    func getToken() -> String? {
        lock.lock(); defer { lock.unlock() }
        return token
    }
    func setToken(_ value: String?) {
        lock.lock(); defer { lock.unlock() }
        token = value
    }
    func incUnauth() {
        lock.lock(); defer { lock.unlock() }
        unauthCount += 1
    }
    func getUnauth() -> Int {
        lock.lock(); defer { lock.unlock() }
        return unauthCount
    }
}

#if !canImport(FoundationNetworking)
final class WsResultBox: @unchecked Sendable {
    private let lock = NSLock()
    private var items: [Cards_MatchServerEvent] = []
    func append(_ msg: Cards_MatchServerEvent) -> Int {
        lock.lock(); defer { lock.unlock() }
        items.append(msg)
        return items.count
    }
    func count() -> Int {
        lock.lock(); defer { lock.unlock() }
        return items.count
    }
    func all() -> [Cards_MatchServerEvent] {
        lock.lock(); defer { lock.unlock() }
        return items
    }
}
#endif

final class AccountErrStore: GappStore<[String], AccountRpcEvent, Never> {
    var sendCount = 0
    var cancelCount = 0

    override func reduceSendRpc(_ state: [String], _ send: GappRpcSend) -> [String] {
        sendCount += 1
        return state
    }

    override func reduceCancelRpc(_ state: [String], _ send: GappRpcSend) -> [String] {
        cancelCount += 1
        return state
    }

    override func reduceRpc(_ state: [String], _ event: AccountRpcEvent) -> [String] {
        switch event {
        case .slow(_, .failure(let err)):
            return state + [String(describing: type(of: err))]
        default:
            return state
        }
    }
}

final class MatchWatchStore: GappStore<[UInt64], MatchRpcEvent, Never> {
    override func reduceRpc(_ state: [UInt64], _ event: MatchRpcEvent) -> [UInt64] {
        switch event {
        case .watch(let msg):
            return state + [msg.pongTs]
        case .connect:
            return state
        }
    }
}

@main
struct E2EClient {
    static func main() async {
        let args = CommandLine.arguments
        guard args.count >= 2, let baseURL = URL(string: args[1]) else {
            fail("usage: E2EClient <baseUrl> [userPrefix]")
        }
        let userPrefix = args.count >= 3 ? args[2] : "swift"

        let box = TokenBox()
        let client = GappClient(
            baseURL: baseURL,
            timeoutMs: 5_000,
            authToken: { box.getToken() },
            onUnauthorized: { _ in box.incUnauth() }
        )

        let account = AccountClient(client: client)
        let decks = DecksClient(client: client)
        let collection = CollectionClient(client: client)
        let league = LeagueClient(client: client)
        let sealed = SealedClient(client: client)
        let match = MatchClient(client: client)
        let errStore = await MainActor.run {
            client.register(AccountErrStore(initialState: []))
        }

        do {
            // 0. Unauthenticated request rejected cleanly + fires onUnauthorized
            do {
                _ = try await decks.listDecks()
                fail("expected unauthenticated error before bootstrap")
            } catch let err as GappRpcError {
                expect(err.is(.unauthenticated), "expected UNAUTHENTICATED, got \(err)")
            }
            expect(box.getUnauth() == 1, "expected unauthCount == 1")

            // 1. Bootstrap guest account with per-call timeout & skipAuth + X-Request-ID
            let boot = try await account.bootstrap(
                .with { $0.deviceLabel = "e2e-swift" },
                options: .init(timeoutMs: 4_000, skipAuth: true, headers: ["X-Request-ID": "e2e-boot-swift"])
            )
            expect(boot.isGuest, "expected guest session")
            expect(!boot.token.isEmpty, "expected non-empty token")
            expect(boot.profile.ratingDelta == Int32.min, "ratingDelta mismatch")
            expect(boot.profile.updatedAt == 9_007_199_254_740_991, "updatedAt mismatch")
            expect(boot.profile.highScore == 9_007_199_254_740_991, "highScore mismatch")

            // 2. Install Bearer token
            box.setToken(boot.token)

            // 3. Initial ListDecks empty
            let initialList = try await decks.listDecks()
            expect(initialList.decks.isEmpty, "expected empty initial decks")

            // 4-5. Invalid deck -> ValidateDeck + SaveDeck structured VALIDATION_ERROR with details
            let badDeck = Cards_Deck.with {
                $0.id = "d-bad"
                $0.name = ""
                $0.conduit = "brass"
                $0.cards = [.with { $0.cardID = "brass_bolt"; $0.count = 5 }]
            }
            let validation = try await decks.validateDeck(badDeck)
            expect(!validation.valid && validation.hasError && !validation.error.isEmpty, "expected invalid deck validation")

            var saveErrCode = ""
            var saveErrField = ""
            do {
                _ = try await decks.saveDeck(badDeck)
                fail("expected saveDeck validation error")
            } catch let err as GappRpcError {
                expect(err.is(.validationError), "expected VALIDATION_ERROR, got \(err)")
                saveErrCode = err.code.rawValue
                saveErrField = err.details["field"] ?? ""
            }
            expect(saveErrField == "name", "expected field=name detail")

            // 6. Save valid deck with Unicode, large payload (~48KB UTF-16 code units matching JS .length), optional omitted vs set
            let largeDesc = String(repeating: "⚙︎", count: 2000) + String(repeating: "A", count: 40000)
            let validDeck = Cards_Deck.with {
                $0.id = "d-1"
                $0.name = "Éther & Brass ⚙︎ — 鋼鉄"
                $0.description_p = largeDesc
                $0.conduit = "brass"
                $0.elo = 1450
                $0.cards = [
                    .with { $0.cardID = "brass_bolt"; $0.count = 3 },
                    .with { $0.cardID = "frost_lance"; $0.count = 2 },
                ]
            }
            let saved1 = try await decks.saveDeck(validDeck)
            expect(saved1.deck.name == validDeck.name, "unicode name mismatch")
            expect(saved1.deck.description_p == largeDesc, "large description mismatch")
            expect(!saved1.deck.hasSecondaryConduit, "expected omitted secondaryConduit")
            expect(saved1.deck.hasElo && saved1.deck.elo == 1450, "elo mismatch")
            expect(saved1.updatedAt == 9_007_199_254_740_991, "saved updatedAt mismatch")

            // 7. Retrieve saved deck
            let list1 = try await decks.listDecks()
            expect(list1.decks.count == 1 && list1.decks[0].deck.id == "d-1", "list1 mismatch")

            // 8. Modify deck (set secondaryConduit)
            var modifiedDeck = validDeck
            modifiedDeck.name = "Brass & Frost v2"
            modifiedDeck.description_p = "compact"
            modifiedDeck.secondaryConduit = "frost"
            let saved2 = try await decks.saveDeck(modifiedDeck)
            expect(saved2.deck.hasSecondaryConduit && saved2.deck.secondaryConduit == "frost", "secondaryConduit mismatch")

            // 9. Exercise BOTH branches of CraftRequest oneof
            let afterSingle = try await collection.craft(.with { $0.cardID = "frost_lance" })
            expect(afterSingle.scrap == 900 && afterSingle.collection["frost_lance"] == 1, "single craft mismatch")

            let afterBatch = try await collection.craft(.with {
                $0.deck = .with {
                    $0.counts = ["brass_bolt": 2, "frost_lance": 1]
                    $0.expectedCost = 300
                }
            })
            expect(afterBatch.scrap == 600, "batch craft scrap mismatch")
            expect(afterBatch.collection["brass_bolt"] == 4, "brass_bolt count mismatch")
            expect(afterBatch.collection["frost_lance"] == 2, "frost_lance count mismatch")
            expect(afterBatch.finishes["brass_bolt"]?.foil == 1, "foil count mismatch")

            // 10-11. Service-qualified dispatch on identical method name GetActive
            let leagueRun = try await league.getActive()
            let sealedRun = try await sealed.getActive()
            expect(leagueRun.runID == "league-42" && leagueRun.wins == UInt32.max, "leagueRun mismatch")
            expect(sealedRun.runID == "sealed-99" && sealedRun.poolCount == 6, "sealedRun mismatch")

            // 12-13. Upgrade guest via Register and verify existing state retained
            let username = "hero_\(userPrefix)"
            let upgraded = try await account.register(.with {
                $0.username = username
                $0.password = "secret-password"
                $0.deviceLabel = "e2e-swift"
            })
            expect(!upgraded.isGuest && upgraded.username == username, "upgrade mismatch")
            box.setToken(upgraded.token)

            let afterUpgradeDecks = try await decks.listDecks()
            expect(afterUpgradeDecks.decks.count == 1 && afterUpgradeDecks.decks[0].deck.name == "Brass & Frost v2", "retained decks mismatch")
            expect(upgraded.profile.scrap == 600, "retained scrap mismatch")

            // 13b. Login with skipAuth: wrong password fails 401 WITHOUT firing onUnauthorized
            let unauthBefore = box.getUnauth()
            do {
                _ = try await account.login(
                    .with { $0.username = username; $0.password = "wrong"; $0.deviceLabel = "e2e-swift" },
                    options: .init(skipAuth: true)
                )
                fail("expected wrong password login failure")
            } catch let err as GappRpcError {
                expect(err.is(.unauthenticated), "expected UNAUTHENTICATED on wrong password")
            }
            expect(box.getUnauth() == unauthBefore, "skipAuth login must not fire onUnauthorized")

            // 14-15. Logout revokes token -> subsequent call rejected + fires onUnauthorized
            _ = try await account.logout()
            do {
                _ = try await decks.listDecks()
                fail("expected unauthenticated after logout")
            } catch let err as GappRpcError {
                expect(err.is(.unauthenticated), "expected UNAUTHENTICATED after logout")
            }
            expect(box.getUnauth() == unauthBefore + 1, "expected onUnauthorized after logout")

            // Re-login with skipAuth, delete deck, verify NOT_FOUND on second delete
            let relogin = try await account.login(
                .with { $0.username = username; $0.password = "secret-password"; $0.deviceLabel = "e2e-swift" },
                options: .init(skipAuth: true)
            )
            box.setToken(relogin.token)
            _ = try await decks.deleteDeck(.with { $0.id = "d-1" })
            do {
                _ = try await decks.deleteDeck(.with { $0.id = "d-1" })
                fail("expected NOT_FOUND on second delete")
            } catch let err as GappRpcError {
                expect(err.is(.notFound), "expected NOT_FOUND, got \(err)")
            }

            // Extra edge cases:
            // A. Per-call timeout fails with transport error (NOT GappRpcError) and reaches registered GappStore!
            await MainActor.run { errStore.state = [] }
            do {
                _ = try await account.slow(.with { $0.delayMs = 500 }, options: .init(timeoutMs: 80))
                fail("expected timeout error")
            } catch is GappRpcError {
                fail("timeout must surface as transport error, not GappRpcError")
            } catch {
                // Expected URLError(.timedOut)
            }
            let errsAfterTimeout = await MainActor.run { errStore.state }
            expect(errsAfterTimeout.count == 1, "expected timeout to reach registered GappStore, got \(errsAfterTimeout)")

            // B. Task cancellation cancels in-flight RPC cleanly, clears typed predicate isLoading, and fires reduceCancelRpc!
            await MainActor.run { errStore.state = [] }
            let slowTask = Task {
                try await account.slow(.with { $0.delayMs = 500 }, options: .init(timeoutMs: 5_000))
            }
            try await Task.sleep(nanoseconds: 30_000_000)
            expect(account.isLoading(.slow) { $0.delayMs == 500 }, "expected typed isLoading(.slow) predicate true")
            expect(!account.isLoading(.slow) { $0.delayMs == 999 }, "expected non-matching predicate false")
            slowTask.cancel()
            do {
                _ = try await slowTask.value
                fail("expected cancellation error")
            } catch is GappRpcError {
                fail("cancellation must not surface as GappRpcError")
            } catch {
                // Expected CancellationError / URLError(.cancelled)
            }
            let errsAfterCancel = await MainActor.run { errStore.state }
            expect(errsAfterCancel.isEmpty, "cancelled RPC must not reach GappStore, got \(errsAfterCancel)")
            let (sendsRecorded, cancelsRecorded) = await MainActor.run {
                (errStore.sendCount, errStore.cancelCount)
            }
            expect(sendsRecorded >= 4, "expected AccountErrStore to observe Account sends, got \(sendsRecorded)")
            expect(cancelsRecorded == 1, "expected reduceCancelRpc to fire on cancel, got \(cancelsRecorded)")
            expect(!account.isLoading(.slow) && !client.isLoading(), "expected account.isLoading(.slow) == false after cancel")

            // C. Invalid protobuf bytes -> 400 VALIDATION_ERROR
            var invalidProtoReq = URLRequest(url: baseURL.appendingPathComponent("rpc/Decks/SaveDeck"))
            invalidProtoReq.httpMethod = "POST"
            invalidProtoReq.setValue("application/x-protobuf", forHTTPHeaderField: "Content-Type")
            invalidProtoReq.setValue("Bearer \(box.getToken() ?? "")", forHTTPHeaderField: "Authorization")
            invalidProtoReq.httpBody = Data([0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01])
            let (rawData, rawResp): (Data, URLResponse) = try await withCheckedThrowingContinuation { cont in
                URLSession.shared.dataTask(with: invalidProtoReq) { data, resp, err in
                    if let err { cont.resume(throwing: err); return }
                    cont.resume(returning: (data ?? Data(), resp!))
                }.resume()
            }
            let rawHTTP = rawResp as! HTTPURLResponse
            let invalidProtoStatus = rawHTTP.statusCode
            let rawJSON = (try? JSONSerialization.jsonObject(with: rawData) as? [String: Any]) ?? [:]
            let invalidProtoCode = (rawJSON["code"] as? String) ?? ""
            expect(invalidProtoStatus == 400 && invalidProtoCode == "VALIDATION_ERROR", "invalid protobuf error mismatch")

            // Verify generated SwiftUI Identifiable conformance compiles & works directly
            func requireIdentifiable<T: Identifiable>(_ item: T) -> T.ID { item.id }
            expect(requireIdentifiable(saved1.deck) == "d-1", "Identifiable id mismatch")

            // D. Generated streaming RPCs (factory-style bidi Connect + server-streaming Watch -> GappStore)
            #if !canImport(FoundationNetworking)
            let wsBox = WsResultBox()
            var activeWs: GappWebSocket<Cards_MatchServerEvent, Cards_MatchClientEvent>?
            try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
                let ws = match.connect(
                    reconnect: false,
                    onOpen: { socket, _ in
                        Task {
                            try? await socket.send(.with { $0.pingTs = 12345 })
                            try? await socket.send(.with { $0.playCardID = "brass_bolt" })
                        }
                    },
                    onMessage: { socket, msg in
                        let count = wsBox.append(msg)
                        if count == 3 {
                            socket.close()
                            cont.resume()
                        }
                    },
                    onError: { socket, err in
                        if wsBox.count() < 3 {
                            socket.close()
                            cont.resume(throwing: err)
                        }
                    }
                )
                activeWs = ws
                ws.connect()
            }
            activeWs?.close()
            let wsEvents = wsBox.all()
            expect(wsEvents.count == 3, "expected 3 WS events")
            expect(wsEvents[0].pongTs == 1, "WS server-first frame mismatch")
            expect(wsEvents[1].pongTs == 12345, "WS pong mismatch")
            expect(wsEvents[2].reward.won && wsEvents[2].reward.profile.scrap == 650, "WS reward profile mismatch")

            // Stream Watch -> GappStore dispatch automatically with zero onMessage boilerplate!
            let watchStore = await MainActor.run {
                client.register(MatchWatchStore(initialState: []))
            }
            let watch = match.watch(reconnect: false)
            watch.connect()
            let deadline = Date().addingTimeInterval(5)
            while Date() < deadline {
                let got = await MainActor.run { watchStore.state }
                if got.count == 2 { break }
                try await Task.sleep(nanoseconds: 10_000_000)
            }
            watch.close()
            let watchPongs = await MainActor.run { watchStore.state }
            expect(watchPongs == [101, 202], "WS Watch GappStore events mismatch: \(watchPongs)")
            #endif

            // Emit identical canonical JSON summary (UTF-16 code unit count matches JS string .length)
            let summary: [String: Any] = [
                "saveErrCode": saveErrCode,
                "saveErrField": saveErrField,
                "unicodeName": saved1.deck.name,
                "largeDescLen": saved1.deck.description_p.utf16.count,
                "secondaryAfterModify": saved2.deck.secondaryConduit,
                "scrapAfterCraft": Int(afterBatch.scrap),
                "brassCount": Int(afterBatch.collection["brass_bolt"] ?? 0),
                "frostCount": Int(afterBatch.collection["frost_lance"] ?? 0),
                "foilCount": Int(afterBatch.finishes["brass_bolt"]?.foil ?? 0),
                "leagueRunId": leagueRun.runID,
                "leagueWins": Int(leagueRun.wins),
                "sealedRunId": sealedRun.runID,
                "sealedPool": Int(sealedRun.poolCount),
                "ratingDelta": Int(boot.profile.ratingDelta),
                "updatedAt": Int(saved1.updatedAt),
                "highScore": Int(boot.profile.highScore),
                "invalidProtoStatus": invalidProtoStatus,
                "invalidProtoCode": invalidProtoCode,
                "timeoutReachedStore": true,
                "cancelSuppressedFromStore": true,
            ]
            let json = try JSONSerialization.data(withJSONObject: summary, options: [.sortedKeys])
            print(String(data: json, encoding: .utf8)!)
        } catch {
            fail("unexpected error: \(error)")
        }
    }
}
