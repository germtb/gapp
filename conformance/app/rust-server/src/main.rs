mod generated;

use std::collections::{BTreeMap, HashMap};
use std::sync::{Arc, Mutex};
use std::time::Duration;

use axum::routing::get;
use axum::{Json, Router};
use gapp::{Dispatcher, GappApp, RpcContext, RpcError, async_auth_middleware, bearer_token};
use generated as pb;
use generated::service::{
    AccountServer, CollectionServer, DecksServer, LeagueServer, SealedServer, register_account,
    register_collection, register_decks, register_league, register_sealed,
};

struct UserRecord {
    id: String,
    username: String,
    password: String,
    is_guest: bool,
    scrap: u32,
    collection: HashMap<String, u32>,
    finishes: HashMap<String, pb::FinishCounts>,
    decks: BTreeMap<String, pb::SavedDeck>,
}

#[derive(Default)]
struct Inner {
    next_user: u64,
    next_tok: u64,
    users: HashMap<String, UserRecord>,
    by_name: HashMap<String, String>,
    tokens: HashMap<String, String>,
    observed: Vec<String>,
}

#[derive(Clone, Default)]
struct AppState(Arc<Mutex<Inner>>);

impl Inner {
    fn issue_token(&mut self, user_id: &str) -> String {
        self.next_tok += 1;
        let tok = format!("tok-{user_id}-{}", self.next_tok);
        self.tokens.insert(tok.clone(), user_id.to_string());
        tok
    }

    fn profile(u: &UserRecord) -> pb::Profile {
        pb::Profile {
            scrap: u.scrap,
            rating_delta: i32::MIN,
            updated_at: 9_007_199_254_740_991,
            high_score: 9_007_199_254_740_991,
            collection: u.collection.clone(),
            finishes: u.finishes.clone(),
        }
    }
}

fn require_user<'a>(
    inner: &'a mut Inner,
    ctx: &RpcContext,
) -> Result<(&'a mut UserRecord, String), RpcError> {
    let (uid, tok) = gapp::require_auth::<(String, String)>(ctx)?;
    let tok = tok.clone();
    let u = inner
        .users
        .get_mut(uid)
        .ok_or_else(|| RpcError::unauthenticated("unknown session"))?;
    Ok((u, tok))
}

fn validate_deck_data(d: &pb::Deck) -> Option<(&'static str, Vec<(&'static str, String)>)> {
    if d.name.trim().is_empty() {
        return Some(("deck name is required", vec![("field", "name".into())]));
    }
    if d.conduit.trim().is_empty() {
        return Some(("conduit is required", vec![("field", "conduit".into())]));
    }
    for c in &d.cards {
        if c.count == 0 || c.count > 4 {
            return Some((
                "card count must be 1..4",
                vec![("field", "cards".into()), ("card_id", c.card_id.clone())],
            ));
        }
    }
    None
}

impl AccountServer for AppState {
    async fn bootstrap(&self, _ctx: RpcContext, req: pb::Device) -> Result<pb::Session, RpcError> {
        if req.device_label.trim().is_empty() {
            return Err(RpcError::validation("device_label required"));
        }
        let mut s = self.0.lock().unwrap();
        s.next_user += 1;
        let uid = format!("u-{}", s.next_user);
        let username = format!("guest-{}", s.next_user);
        let u = UserRecord {
            id: uid.clone(),
            username: username.clone(),
            password: String::new(),
            is_guest: true,
            scrap: 1000,
            collection: HashMap::from([("brass_bolt".to_string(), 2)]),
            finishes: HashMap::from([(
                "brass_bolt".to_string(),
                pb::FinishCounts {
                    foil: 1,
                    prismatic: 0,
                },
            )]),
            decks: BTreeMap::new(),
        };
        let profile = Inner::profile(&u);
        s.users.insert(uid.clone(), u);
        let token = s.issue_token(&uid);
        Ok(pb::Session {
            user_id: uid,
            username,
            is_guest: true,
            token,
            profile: Some(profile),
        })
    }

    async fn register(
        &self,
        ctx: RpcContext,
        req: pb::Credentials,
    ) -> Result<pb::Session, RpcError> {
        if req.username.len() < 3 || req.password.len() < 4 {
            return Err(RpcError::validation("invalid credentials")
                .with_details([("field", "credentials")]));
        }
        let mut s = self.0.lock().unwrap();
        if s.by_name.contains_key(&req.username) {
            return Err(RpcError::already_exists("username already exists"));
        }
        let (u, _) = require_user(&mut s, &ctx)?;
        u.username = req.username.clone();
        u.password = req.password;
        u.is_guest = false;
        let uid = u.id.clone();
        let profile = Inner::profile(u);
        s.by_name.insert(req.username.clone(), uid.clone());
        let token = s.issue_token(&uid);
        Ok(pb::Session {
            user_id: uid,
            username: req.username,
            is_guest: false,
            token,
            profile: Some(profile),
        })
    }

    async fn login(&self, _ctx: RpcContext, req: pb::Credentials) -> Result<pb::Session, RpcError> {
        let mut s = self.0.lock().unwrap();
        let uid = s
            .by_name
            .get(&req.username)
            .cloned()
            .ok_or_else(|| RpcError::unauthenticated("invalid username or password"))?;
        let (username, is_guest, profile) = {
            let u = s
                .users
                .get(&uid)
                .ok_or_else(|| RpcError::unauthenticated("invalid username or password"))?;
            if u.password != req.password {
                return Err(RpcError::unauthenticated("invalid username or password"));
            }
            (u.username.clone(), u.is_guest, Inner::profile(u))
        };
        let token = s.issue_token(&uid);
        Ok(pb::Session {
            user_id: uid,
            username,
            is_guest,
            token,
            profile: Some(profile),
        })
    }

    async fn logout(&self, ctx: RpcContext, _req: pb::Empty) -> Result<pb::Empty, RpcError> {
        let mut s = self.0.lock().unwrap();
        let (_, tok) = require_user(&mut s, &ctx)?;
        s.tokens.remove(&tok);
        Ok(pb::Empty {})
    }

    async fn slow(&self, _ctx: RpcContext, req: pb::SlowRequest) -> Result<pb::Empty, RpcError> {
        tokio::time::sleep(Duration::from_millis(u64::from(req.delay_ms))).await;
        Ok(pb::Empty {})
    }
}

impl DecksServer for AppState {
    async fn list_decks(&self, ctx: RpcContext, _req: pb::Empty) -> Result<pb::DeckList, RpcError> {
        let mut s = self.0.lock().unwrap();
        let (u, _) = require_user(&mut s, &ctx)?;
        Ok(pb::DeckList {
            decks: u.decks.values().cloned().collect(),
        })
    }

    async fn save_deck(&self, ctx: RpcContext, req: pb::Deck) -> Result<pb::SavedDeck, RpcError> {
        if let Some((msg, details)) = validate_deck_data(&req) {
            return Err(RpcError::validation(msg).with_details(details));
        }
        let mut s = self.0.lock().unwrap();
        let (u, _) = require_user(&mut s, &ctx)?;
        let saved = pb::SavedDeck {
            deck: Some(req.clone()),
            updated_at: 9_007_199_254_740_991,
        };
        u.decks.insert(req.id, saved.clone());
        Ok(saved)
    }

    async fn delete_deck(&self, ctx: RpcContext, req: pb::DeckId) -> Result<pb::Empty, RpcError> {
        let mut s = self.0.lock().unwrap();
        let (u, _) = require_user(&mut s, &ctx)?;
        if u.decks.remove(&req.id).is_none() {
            return Err(RpcError::not_found("deck not found"));
        }
        Ok(pb::Empty {})
    }

    async fn validate_deck(
        &self,
        ctx: RpcContext,
        req: pb::Deck,
    ) -> Result<pb::DeckValidation, RpcError> {
        {
            let mut s = self.0.lock().unwrap();
            let _ = require_user(&mut s, &ctx)?;
        }
        if let Some((msg, _)) = validate_deck_data(&req) {
            return Ok(pb::DeckValidation {
                valid: false,
                error: Some(msg.to_string()),
            });
        }
        Ok(pb::DeckValidation {
            valid: true,
            error: None,
        })
    }
}

impl CollectionServer for AppState {
    async fn craft(
        &self,
        ctx: RpcContext,
        req: pb::CraftRequest,
    ) -> Result<pb::Profile, RpcError> {
        let mut s = self.0.lock().unwrap();
        let (u, _) = require_user(&mut s, &ctx)?;
        match req.order {
            Some(pb::craft_request::Order::CardId(cid)) => {
                if u.scrap < 100 {
                    return Err(RpcError::validation("insufficient scrap"));
                }
                u.scrap -= 100;
                *u.collection.entry(cid).or_insert(0) += 1;
            }
            Some(pb::craft_request::Order::Deck(deck)) => {
                let total: u32 = deck.counts.values().map(|n| n * 100).sum();
                if total != deck.expected_cost {
                    return Err(RpcError::validation("cost mismatch"));
                }
                if u.scrap < total {
                    return Err(RpcError::validation("insufficient scrap"));
                }
                u.scrap -= total;
                for (cid, n) in deck.counts {
                    *u.collection.entry(cid).or_insert(0) += n;
                }
            }
            None => return Err(RpcError::validation("missing craft order")),
        }
        Ok(Inner::profile(u))
    }
}

impl LeagueServer for AppState {
    async fn get_active(
        &self,
        ctx: RpcContext,
        _req: pb::Empty,
    ) -> Result<pb::LeagueRun, RpcError> {
        let mut s = self.0.lock().unwrap();
        let _ = require_user(&mut s, &ctx)?;
        Ok(pb::LeagueRun {
            run_id: "league-42".into(),
            wins: u32::MAX,
        })
    }
}

impl SealedServer for AppState {
    async fn get_active(
        &self,
        ctx: RpcContext,
        _req: pb::Empty,
    ) -> Result<pb::SealedRun, RpcError> {
        let mut s = self.0.lock().unwrap();
        let _ = require_user(&mut s, &ctx)?;
        Ok(pb::SealedRun {
            run_id: "sealed-99".into(),
            pool_count: 6,
        })
    }
}

#[tokio::main]
async fn main() {
    let state = Arc::new(AppState::default());
    let mut d = Dispatcher::new();
    {
        let st = Arc::clone(&state);
        d.observe(move |ev| {
            st.0.lock().unwrap().observed.push(ev.method.to_string());
        });
    }
    {
        let st = Arc::clone(&state);
        d.use_middleware(async_auth_middleware(move |headers| {
            let st = Arc::clone(&st);
            async move {
                let Some(tok) = bearer_token(&headers) else {
                    return Ok(None);
                };
                let uid = st.0.lock().unwrap().tokens.get(tok).cloned();
                Ok(uid.map(|u| (u, tok.to_string())))
            }
        }));
    }

    register_account(&mut d, Arc::clone(&state));
    register_decks(&mut d, Arc::clone(&state));
    register_collection(&mut d, Arc::clone(&state));
    register_league(&mut d, Arc::clone(&state));
    register_sealed(&mut d, Arc::clone(&state));

    let debug_state = Arc::clone(&state);
    let debug_routes = Router::new().route(
        "/debug/observed",
        get(move || {
            let st = Arc::clone(&debug_state);
            async move { Json(st.0.lock().unwrap().observed.clone()) }
        }),
    );

    let ws_auth_state = Arc::clone(&state);
    let ws_handler_state = Arc::clone(&state);
    let ws_cfg = gapp::WsConfig::default().with_auth(move |headers| {
        let st = Arc::clone(&ws_auth_state);
        async move {
            let Some(tok) = gapp::ws_bearer_token(&headers) else {
                return Ok(None);
            };
            let uid = st.0.lock().unwrap().tokens.get(&tok).cloned();
            Ok(uid)
        }
    });

    let app = GappApp::new(d.into_shared())
        .ws(
            "/ws/match",
            ws_cfg,
            move |mut conn: gapp::WsConn<pb::MatchClientEvent, pb::MatchServerEvent>| {
                let st = Arc::clone(&ws_handler_state);
                async move {
                    let uid = conn.extensions().get::<String>().cloned().unwrap_or_default();
                    // Push an unsolicited server-first binary frame immediately after HTTP 101
                    if conn
                        .send(&pb::MatchServerEvent {
                            payload: Some(pb::match_server_event::Payload::PongTs(1)),
                        })
                        .await
                        .is_err()
                    {
                        return;
                    }
                    while let Some(Ok(msg)) = conn.recv().await {
                        match msg.payload {
                            Some(pb::match_client_event::Payload::PingTs(ts)) => {
                                let _ = conn
                                    .send(&pb::MatchServerEvent {
                                        payload: Some(pb::match_server_event::Payload::PongTs(ts)),
                                    })
                                    .await;
                            }
                            Some(pb::match_client_event::Payload::PlayCardId(_)) => {
                                let prof = {
                                    let mut inner = st.0.lock().unwrap();
                                    inner.users.get_mut(&uid).map(|u| {
                                        u.scrap += 50;
                                        Inner::profile(u)
                                    })
                                };
                                if let Some(profile) = prof {
                                    let _ = conn
                                        .send(&pb::MatchServerEvent {
                                            payload: Some(pb::match_server_event::Payload::Reward(
                                                pb::MatchReward {
                                                    won: true,
                                                    profile: Some(profile),
                                                },
                                            )),
                                        })
                                        .await;
                                }
                            }
                            None => {}
                        }
                    }
                }
            },
        )
        .merge(debug_routes)
        .into_router();

    let addr = std::env::var("E2E_ADDR").unwrap_or_else(|_| "127.0.0.1:0".into());
    let listener = tokio::net::TcpListener::bind(&addr).await.unwrap();
    let local = listener.local_addr().unwrap();
    println!("READY http://{local}");
    axum::serve(listener, app).await.unwrap();
}
