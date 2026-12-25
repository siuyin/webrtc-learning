# Learning Rust — the `03-signaling-rust` signaling server

This guide walks through every line of the signaling server source,
split across `lib.rs`, `main.rs`, `hub.rs`, `signal.rs`, `web.rs`, and
`assets.rs`. It assumes you know Go well but have never written Rust.
Where a Rust concept has a Go analog, it's shown side by side.

Read it with `src/` open next to this file; line references use `file:line`
form, relative to `src/` (e.g. `hub.rs:35` is `src/hub.rs:35`). Sections
follow the source top to bottom.

---

## Table of contents

1. [Rust for Go programmers — mental model](#1-rust-for-go-programmers-mental-model)
2. [Crate layout & imports](#2-crate-layout--imports)
3. [Type aliases and `struct Hub` (`hub.rs:11–19`)](#3-type-aliases-and-struct-hub-hubrs1119)
4. [`impl Hub` (`hub.rs:21–99`)](#4-impl-hub-hubrs2199)
5. [`ConnectParams` + room validation (`web.rs:18–31`)](#5-connectparams--room-validation-webrs1831)
6. [`websocket_handler` (`web.rs:33–45`)](#6-websocket-handler-webrs3345)
7. [`Signal`, `Flow`, `classify`, `handle_frame` (`signal.rs:5–65`)](#7-signal-flow-classify-handle-frame-signalrs565)
8. [`handle_socket` (`web.rs:51–113`)](#8-handle-socket-webrs51113)
9. [`app`, `main`, and `lib` (`web.rs:115–121`, `main.rs:1–15`, `lib.rs:1–4`)](#9-app-main-and-lib-webrs115121-mainrs1-15-librs1-4)
10. [Ownership map: one message end to end](#10-ownership-map-one-message-end-to-end)
11. [Error handling across the server](#11-error-handling-across-the-server)
12. [Quick syntax reference](#12-quick-syntax-reference)
13. [Embedded static assets & tests](#13-embedded-static-assets--tests)

---

## 1. Rust for Go programmers — mental model

Three rules explain 90 % of this codebase:

| Question | Go | Rust |
|---|---|---|
| Who owns this value? | GC decides; pointers are shared implicitly | Exactly one owner at a time; values **move** by default |
| Can I read while someone else writes? | `sync.RWMutex`, race if you forget | Borrow checker enforces it at compile time |
| Did something fail? | `(val, err)`, check `err != nil` | `Result<T, E>` or `Option<T>`; you *must* handle both cases |

| Concept | Go | Rust |
|---|---|---|
| Build unit | `package` / `module` | `crate` / `module`; `use` instead of `import` |
| Variable | `x := 5` (mutable by default) | `let x = 5` (immutable by default); `let mut x = 5` |
| Missing value | `nil` | `Option<T>` (`Some(v)` / `None`) |
| Error return | `(T, error)` | `Result<T, E>` (`Ok(v)` / `Err(e)`) |
| Sum type | interface + type switch | `enum` + `match` (exhaustive by default) |
| Struct field tags | `` `json:"room"` `` | `#[derive(Deserialize)]` via serde |
| Shared mutable state | pointer + `sync.Mutex` | `Arc<Mutex<T>>` (atomically ref-counted mutex) |
| Goroutine | `go f()` | `tokio::spawn(async { ... })` |
| Channel | `make(chan T)` | `mpsc::unbounded_channel::<T>()` |
| select | `select { case ... }` | `tokio::select! { ... }` |
| Print | `fmt.Println` | `println!` macro |
| Type cast | `string(b)` | `b.into()` / `.to_string()` / `as` |

Ownership quick-start: assigning a value to a second variable **moves** it
in Rust (like copying a Go slice header that owns the backing array — after
the copy the original variable can't be used). To keep using both, you
either pass references (`&T`, like a Go pointer) or clone explicitly
(`.clone()`).

---

## 2. Crate layout & imports

The server is a library crate (`signaling_rust`) plus a thin binary entry point:

| File | Role |
|---|---|
| `lib.rs:1–4` | Declares the four public modules: `assets`, `hub`, `signal`, `web`. |
| `main.rs:1–15` | Binary entry point: builds `Hub`, builds `app`, binds `:8080`, serves. |
| `hub.rs` | In-memory room hub (`Hub`, `ClientId`, `Sender`, …). |
| `signal.rs` | Frame classification (`Signal`, `Flow`, `classify`, `handle_frame`). |
| `web.rs` | HTTP/WebSocket layer: `ConnectParams`, `validate_room`, `websocket_handler`, `handle_socket`, `app`. |
| `assets.rs` | Compile-time embedded `static/` tree (`STATIC_DIR`, `content_type`, `static_handler`). |

`main.rs` — the whole binary:

```rust
use std::sync::Arc;

use signaling_rust::{hub::Hub, web::app};

#[tokio::main]
async fn main() {
    let hub = Arc::new(Hub::new());
    let app = app(hub);

    let listener = tokio::net::TcpListener::bind("0.0.0.0:8080").await.unwrap();

    println!("Rust signaling server listening on :8080");

    axum::serve(listener, app).await.unwrap();
}
```

`lib.rs` — module declarations:

```rust
pub mod assets;
pub mod hub;
pub mod signal;
pub mod web;
```

Each module brings in its own `use` items, so there is no single imports
block to walk line by line. The cross-module ones you'll see most:

- `axum::{Router, extract::{Query, State}, …}`, `futures_util::{SinkExt, StreamExt}`, `tokio::sync::mpsc` — in `web.rs` (and `assets.rs` for its handler).
- `serde::Deserialize` — derive on `web.rs:18` for `ConnectParams`.
- `serde_json::json!` — JSON literals, used in `web.rs` and `signal.rs`.
- `include_dir::{include_dir, Dir}` — `assets.rs:6`; embeds `static/` into the binary.
- `std::sync::{Arc, Mutex}`, `std::collections::HashMap`, `std::sync::atomic::{AtomicU64, Ordering}` — `hub.rs`.
- `use http_body_util::BodyExt as _` — only inside test modules (`web.rs:127`, `assets.rs:50`) to bring `.collect()` into scope without binding a name.

**Traits** (`Deserialize`, `SinkExt`, `StreamExt`): think of them as Go
interfaces that you opt a type into. `#[derive(Deserialize)]` on
`web.rs:18` tells the compiler to generate JSON-deserialization code for
`ConnectParams` automatically — like `encoding/json` struct tags, but
derived at compile time instead of via reflection.

**`Body`, `Uri`, `header`** from `axum::http` are used by `static_handler`
(`assets.rs`) to build and inspect HTTP responses; `include_dir` embeds
the `static/` tree into the binary at compile time (Go's `//go:embed`
analog).

---

## 3. Type aliases and `struct Hub` (`hub.rs:11–19`)

```rust
pub type ClientId = u64;
pub type Sender = mpsc::UnboundedSender<String>;
pub type RoomClients = HashMap<ClientId, Sender>;
pub type Rooms = HashMap<String, RoomClients>;

pub struct Hub {
    rooms: Mutex<Rooms>,
    next_client_id: AtomicU64,
}
```

| Line | Code | What it means | Go comparison |
|---|---|---|---|
| `hub.rs:11` | `pub type ClientId = u64;` | Readable name for the unique client id. Zero-cost alias; `ClientId` is exactly `u64` at runtime. | A plain `uint64` you name for clarity. |
| `hub.rs:12` | `pub type Sender = mpsc::UnboundedSender<String>;` | One end of an async channel; multiple producers, one consumer, no buffer limit. Aliased so the long generic reads as a word. Renamed `ClientSender` → `Sender` in the refactor. | A `chan string` you can send to but not receive from. |
| `hub.rs:13` | `pub type RoomClients = HashMap<ClientId, Sender>;` | Per-room map: client id → outgoing sender. | `map[uint64]chan<- string` |
| `hub.rs:14` | `pub type Rooms = HashMap<String, RoomClients>;` | Top-level map: room name → per-room client map. | `map[string]map[uint64]chan<- string` |
| `hub.rs:16–19` | `pub struct Hub { ... }` | Declares a struct with two fields; `pub` so other modules (`web.rs`, `main.rs`) can construct and share it. | `type Hub struct { ... }` |
| `hub.rs:17` | `rooms: Mutex<Rooms>` | The field's *type* wraps the data in a `Mutex`. You can't touch the map without locking the mutex. The alias keeps the declaration readable instead of spelling out the four-deep generic. | In Go you'd write `rooms map[...]` plus a separate `mu sync.Mutex` field and remember to lock it. Rust ties them together: the mutex *is* the container. |
| `hub.rs:18` | `next_client_id: AtomicU64` | An atomically incremented counter for unique client ids. | `var next uint64` + `sync/atomic` |

Key difference: in Go the mutex is *separate* from the data it guards
(and the compiler won't remind you to lock it). In Rust the `Mutex<T>`
**wraps** `T` — you must lock the mutex to get at the `HashMap` inside,
and the lock guard is automatically released when it goes out of scope
(like `defer mu.Unlock()` but guaranteed by the compiler).

---

## 4. `impl Hub` (`hub.rs:21–99`)

The hub lives in `hub.rs` now. All six methods are `pub`, plus a new
`impl Default for Hub` (`hub.rs:95–99`).

### 4a. `Hub::new` (`hub.rs:22–27`)

```rust
impl Hub {
    pub fn new() -> Self {
        Self {
            rooms: Mutex::new(HashMap::new()),
            next_client_id: AtomicU64::new(1),
        }
    }
```

| Line | Code | What it means | Go comparison |
|---|---|---|---|
| `hub.rs:21` | `impl Hub {` | Start an implementation block: methods belonging to `Hub`. | Methods on a named type; Go puts the receiver in the func signature, Rust uses `impl Type`. |
| `hub.rs:22` | `pub fn new() -> Self {` | Associated function (like a constructor). `Self` = `Hub`. Now `pub` so `main.rs` can call it. | `func NewHub() *Hub { return &Hub{...} }` |
| `hub.rs:23–26` | `Self { rooms: ..., next_client_id: ... }` | Construct and return. Last expression is the return value; no `return` needed. | `return &Hub{rooms: ..., next: ...}` |
| `hub.rs:24` | `Mutex::new(HashMap::new())` | Wrap an empty `Rooms` map in a mutex. | `&sync.Mutex{}` around a `make(map...)` — but Rust requires the wrapper. |
| `hub.rs:25` | `AtomicU64::new(1)` | Atomic counter starting at 1. | `var next uint64 = 1` accessed via `atomic` package. |

**No `return` keyword:** Rust returns the final expression of a block
(if it doesn't end with `;`). This is idiomatic, like Go's naked `return`
but more common here.

---

### 4b. `Hub::next_id` (`hub.rs:29–31`)

```rust
    pub fn next_id(&self) -> ClientId {
        self.next_client_id.fetch_add(1, Ordering::Relaxed)
    }
```

| Line | Code | What it means | Go comparison |
|---|---|---|---|
| `hub.rs:29` | `pub fn next_id(&self) -> ClientId` | Method with an immutable receiver (`&self`). Returns `ClientId` (alias for `u64`). | `func (h *Hub) nextID() uint64` |
| `hub.rs:30` | `self.next_client_id.fetch_add(1, Ordering::Relaxed)` | Atomically add 1 and return the *previous* value. | `atomic.AddUint64(&h.next, 1)` then subtract 1, or use a separate counter. |
| `hub.rs:30` | `Ordering::Relaxed` | Memory-ordering hint for the atomic op. | No direct Go equivalent; `sync/atomic` defaults to sequential consistency. |

Note `&self` — the method doesn't need `&mut self` because `AtomicU64`
mutates its interior without needing exclusive access to the `Hub`. This
is **interior mutability**: the data changes through the atomic even
though `self` is shared/immutable. Go would need the receiver to be a
pointer regardless; Rust distinguishes "I only read `Hub` fields" from
"I mutate a field interiorly".

---

### 4c. `Hub::add` (`hub.rs:34–42`)

```rust
    pub fn add(&self, room: &str, id: ClientId, tx: Sender) -> usize {
        let mut rooms = self.rooms.lock().unwrap();

        let clients = rooms.entry(room.to_string()).or_default();

        clients.insert(id, tx);

        clients.len()
    }
```

| Line | Code | What it means | Go comparison |
|---|---|---|---|
| `hub.rs:34` | `pub fn add(&self, room: &str, id: ClientId, tx: Sender) -> usize` | `&self` = read-only receiver. `&str` = borrowed string slice (no copy). `id` is `ClientId` (`u64`). `tx` is `Sender` and moves into the function by value. | `func (h *Hub) add(room string, id uint64, tx chan<- string) int` |
| `hub.rs:35` | `let mut rooms = self.rooms.lock().unwrap();` | Lock the mutex. `lock()` returns a `LockResult<MutexGuard>`; `unwrap()` panics if the lock is poisoned (rare). The guard `rooms` derefs to the `Rooms` map. | `h.mu.Lock()` / `defer h.mu.Unlock()` — here the guard's drop at end of scope unlocks automatically. `let mut` needed because we mutate the map. |
| `hub.rs:37` | `rooms.entry(room.to_string()).or_default()` | Get-or-create the inner `RoomClients` map for `room`. `entry` returns an `Entry` enum; `or_default()` inserts an empty map if absent. | `if clients, ok := h.rooms[room]; !ok { clients = make(...); h.rooms[room] = clients }` |
| `hub.rs:39` | `clients.insert(id, tx);` | Insert the sender channel keyed by client id. `tx` **moves** into the map — `add` can't use `tx` afterward. | Map assignment copies the channel reference; both sides still work. |
| `hub.rs:41` | `clients.len()` | Return value (last expression). | `return len(clients)` |

**`room.to_string()`**: `room` is `&str` (borrowed), but `HashMap` keys are
owned `String`. `.to_string()` clones the data into a new owned `String`.
Go strings are immutable and comparable, so `map[string]...` works directly;
Rust `&str` is a view, so ownership must be established for storage.

---

### 4d. `Hub::remove` (`hub.rs:45–55`)

```rust
    pub fn remove(&self, room: &str, id: ClientId) {
        let mut rooms = self.rooms.lock().unwrap();

        if let Some(clients) = rooms.get_mut(room) {
            clients.remove(&id);

            if clients.is_empty() {
                rooms.remove(room);
            }
        }
    }
```

| Line | Code | What it means | Go comparison |
|---|---|---|---|
| `hub.rs:45` | `let mut rooms = ...lock().unwrap()` | Same lock pattern as `add`. | `h.mu.Lock()` / `defer Unlock()` |
| `hub.rs:48` | `if let Some(clients) = rooms.get_mut(room)` | `get_mut` returns `Option<&mut RoomClients>`. `if let Some` destructures: only enters the body if present, binding `clients`. | `if clients, ok := h.rooms[room]; ok { ... }` |
| `hub.rs:49` | `clients.remove(&id)` | Remove entry by id. `&id` borrows id for the lookup. | `delete(clients, id)` |
| `hub.rs:51–52` | `if clients.is_empty() { rooms.remove(room); }` | Drop the outer room entry when no clients remain. | `if len(clients) == 0 { delete(h.rooms, room) }` |

`if let` is Rust's compact form of Go's comma-ok idiom: handle the `Some`
case inline, ignore the `None` case.

---

### 4e. `Hub::recipients` + `Hub::broadcast` (`hub.rs:58–82`)

`broadcast` is split into two small pieces so each one does a single,
obvious thing: `recipients` snapshots the senders while holding the lock,
and `broadcast` sends outside the lock.

```rust
    /// Snapshot the senders of every client in the room except `sender_id`.
    pub fn recipients(&self, room: &str, sender_id: ClientId) -> Vec<Sender> {
        let rooms = self.rooms.lock().unwrap();

        let mut recipients = Vec::new();
        if let Some(clients) = rooms.get(room) {
            for (id, tx) in clients {
                if *id != sender_id {
                    recipients.push(tx.clone());
                }
            }
        }
        recipients
    }

    /// Forward a message to every other client in the room.
    ///
    /// Senders are captured while locked; the lock is released when
    /// `recipients` returns, so no mutex is held while sending messages.
    pub fn broadcast(&self, room: &str, sender_id: ClientId, message: String) {
        let recipients = self.recipients(room, sender_id);

        for tx in recipients {
            let _ = tx.send(message.clone());
        }
    }
```

| Line | Code | What it means | Go comparison |
|---|---|---|---|
| `hub.rs:58` | `pub fn recipients(&self, room: &str, sender_id: ClientId) -> Vec<Sender>` | New helper: collect the senders of all room members except `sender_id`, returned as an owned `Vec`. | A helper func returning `[]chan<- string`. |
| `hub.rs:59` | `let rooms = self.rooms.lock().unwrap();` | Lock the rooms map. The guard is dropped when `recipients` returns, so the lock is **not** held while sending. | `h.mu.Lock()` / `defer h.mu.Unlock()` |
| `hub.rs:62` | `if let Some(clients) = rooms.get(room)` | `get(room)` returns `Option<&RoomClients>`; enter the body only if the room exists. | `if clients, ok := h.rooms[room]; ok { ... }` |
| `hub.rs:63–67` | `for (id, tx) in clients { if *id != sender_id { recipients.push(tx.clone()); } }` | Plain `for` loop over the room's clients. `*id` dereferences `&ClientId` to `ClientId`; `tx.clone()` cheaply clones the sender handle (an Arc-like pointer, not a deep copy). | `for id, tx := range clients { if *id != senderId { recipients = append(recipients, tx) } }` |
| `hub.rs:76` | `pub fn broadcast(&self, room: &str, sender_id: ClientId, message: String)` | Takes ownership of `message`. | `message string` — Go strings are cheap to pass; Rust moves ownership unless you borrow (`&str`). |
| `hub.rs:77` | `let recipients = self.recipients(room, sender_id);` | Snapshot recipients under the lock; lock released before sending. | Call the helper, then unlock. |
| `hub.rs:79–81` | `for tx in recipients { let _ = tx.send(message.clone()); }` | Send outside the lock. `tx.send` returns `Result`; `let _ =` discards it (don't crash if one peer is gone). `message.clone()` clones the string bytes per recipient. | Loop over slice, `ch <- msg`; ignoring send errors isn't idiomatic Go but the channel is one-way here. |

**Why two functions?** Putting the lock and the iterator chain inside
`broadcast` crams locking, filtering, and cloning into one expression.
`recipients` handles the locked snapshot with an ordinary `for` loop;
`broadcast` then sends outside the lock, mirroring how you'd write it in
Go: lock, build a slice, unlock, then `range` over the slice sending.

**Why clone per recipient?** `message` is moved into the first `send` if
we don't clone. `tx.clone()` duplicates the *handle* to the channel, so
every recipient gets an independent send. `message.clone()` duplicates the
string bytes because each send consumes ownership.

---

### 4f. `Hub::send_event` (`hub.rs:85–92`)

```rust
    pub fn send_event(&self, tx: &Sender, event: &str) {
        let message = json!({
            "type": event
        })
        .to_string();

        let _ = tx.send(message);
    }
```

| Line | Code | What it means | Go comparison |
|---|---|---|---|
| `hub.rs:85` | `tx: &Sender` | Borrow the sender; don't take ownership. | `tx chan<- string` |
| `hub.rs:86–88` | `json!({ "type": event }).to_string()` | Build JSON via the `json!` macro, then stringify. | `json.Marshal(map[string]any{"type": event})` then `string(...)` |
| `hub.rs:91` | `let _ = tx.send(message);` | Send; ignore result with `let _ =`. | `tx <- msg` (ignoring a closed-channel panic isn't possible in Go; here we just don't check) |

`tx.send(message)` **moves** `message` into the channel; `send_event`
can't use `message` afterward — exactly like sending a slice-backed value
where the receiver takes over the backing array.

---

### 4g. `impl Default for Hub` (`hub.rs:95–99`)

```rust
impl Default for Hub {
    fn default() -> Self {
        Self::new()
    }
}
```

Derives `Hub::default()` so `Hub` can be used where a `Default` bound is
needed; it simply delegates to `Hub::new()`.

---

## 5. `ConnectParams` + room validation (`web.rs:18–31`)

`web.rs` now holds the HTTP/WebSocket layer. `ConnectParams` and the new
`validate_room` guard:

```rust
#[derive(serde::Deserialize)]
pub struct ConnectParams {
    pub room: String,
}

/// Validate the room query parameter before upgrading the WebSocket.
///
/// Returns an HTTP 400 when the room is empty or longer than 64 bytes.
pub fn validate_room(room: &str) -> Result<(), Response> {
    if room.is_empty() || room.len() > 64 {
        return Err((StatusCode::BAD_REQUEST, "Invalid room").into_response());
    }
    Ok(())
}
```

| Line | Code | What it means | Go comparison |
|---|---|---|---|
| `web.rs:18` | `#[derive(serde::Deserialize)]` | Attribute: ask the compiler to generate `Deserialize` impl for this struct. Fully qualified path since `web.rs` imports items selectively. | Go struct tags: `` `json:"room"` `` + `json.Unmarshal` at runtime. Rust does it at compile time via code generation (procedural macro). |
| `web.rs:19–21` | `pub struct ConnectParams { pub room: String }` | Struct with one owned `String` field; `pub` because `websocket_handler` destructures it via axum's `Query` extractor. | `type ConnectParams struct { Room string `json:"room"` }` |
| `web.rs:26–31` | `pub fn validate_room(room: &str) -> Result<(), Response>` | Rejects an empty or >64-byte room by returning an HTTP 400 `Response` early. Callers use `if let Err(response) = validate_room(...) { return response; }`. | `if room == "" || len(room) > 64 { http.Error(w, "Invalid room", http.StatusBadRequest); return }` |

Serde's `Deserialize` reads the `?room=...` query string and fills the
struct automatically.

---

## 6. `websocket_handler` (`web.rs:33–45`)

```rust
pub async fn websocket_handler(
    ws: WebSocketUpgrade,
    Query(params): Query<ConnectParams>,
    State(hub): State<Arc<Hub>>,
) -> Response {
    let room = params.room;

    if let Err(response) = validate_room(&room) {
        return response;
    }

    ws.on_upgrade(move |socket| handle_socket(socket, hub, room))
}
```

| Line | Code | What it means | Go comparison |
|---|---|---|---|
| `web.rs:33` | `pub async fn websocket_handler(...)` | Async function; returns a future that the Tokio runtime polls. | `http.Handler` — but the body can `.await` without blocking a thread. |
| `web.rs:34` | `ws: WebSocketUpgrade` | Axum extractor: pulls the WebSocket upgrade request from the HTTP request. | Part of `http.Request` handling; axum extracts it for you. |
| `web.rs:35` | `Query(params): Query<ConnectParams>` | Extractor: parse `?room=...` into `ConnectParams`, bind to `params`. Destructuring in function arguments. | `room := r.URL.Query().Get("room")` plus manual validation. |
| `web.rs:36` | `State(hub): State<Arc<Hub>>` | Extractor: pull shared app state (an `Arc<Hub>`) bound to `hub`. | Passing a shared pointer through closure or context; axum injects it via `State`. |
| `web.rs:37` | `) -> Response {` | Returns an axum `Response`. | `http.Handler` writes to `ResponseWriter`; here you return the response value. |
| `web.rs:38` | `let room = params.room;` | Move the `String` out of the struct. | `room := params.Room` (Go strings copy the header, not bytes) |
| `web.rs:40–42` | `if let Err(response) = validate_room(&room) { return response; }` | Delegates room validation to `validate_room` (`web.rs:26`); returns its 400 early if invalid. | `if err := validateRoom(room); err != nil { http.Error(w, err.Error(), 400); return }` |
| `web.rs:44` | `ws.on_upgrade(move |socket| handle_socket(socket, hub, room))` | Register the upgrade callback. `move` captures `hub` and `room` by value (moves them into the closure). | `go func() { ... }(hub, room)` — `move` is like explicitly listing captured variables so they're owned by the closure/thread. |

**`move` closures**: By default Rust closures borrow captured variables.
`move` forces ownership transfer into the closure — necessary here because
the closure may outlive the calling function (it runs when the WebSocket
actually upgrades). Go goroutines capture by reference implicitly; Rust
makes the capture mode explicit.

## 7. `Signal`, `Flow`, `classify`, `handle_frame` (`signal.rs:5–65`)

`signal.rs` holds the incoming-half logic, formerly nested four `match`
levels deep inside the select loop. It is now split into small pieces:

- `Signal` — what a parsed JSON frame means (`Relay` or `Unsupported`).
- `classify` — a pure function that classifies a JSON text frame.
- `Flow` — whether to keep going (`Continue`) or end the connection (`Stop`).
- `handle_frame` — handles one incoming frame and returns a `Flow`.

Splitting them apart makes each piece easy to test in isolation (see the
tests in Section 13c) and keeps the `select!` loop itself short.

```rust
use super::hub::{ClientId, Hub};
use axum::extract::ws::Message;

/// Classification of a parsed JSON text frame.
#[derive(Debug, PartialEq, Eq)]
pub enum Signal {
    /// A signal worth relaying to other peers (`offer`, `answer`, `candidate`).
    Relay,
    /// A message we log but do not relay. Holds the type string when present.
    Unsupported(Option<String>),
}

/// Classify a JSON text frame: `Relay` for `offer`/`answer`/`candidate`,
/// `Unsupported` for anything else.
pub fn classify(json: &str) -> Result<Signal, serde_json::Error> {
    let value: serde_json::Value = serde_json::from_str(json)?;

    match value["type"].as_str() {
        Some("offer") | Some("answer") | Some("candidate") => Ok(Signal::Relay),
        Some(other) => Ok(Signal::Unsupported(Some(other.to_string()))),
        None => Ok(Signal::Unsupported(None)),
    }
}

/// What to do after handling an incoming WebSocket frame.
#[derive(Debug, PartialEq, Eq)]
pub enum Flow {
    Continue,
    Stop,
}

/// Handle one incoming frame from the browser.
///
/// Returns `Flow::Stop` when the connection should end (close frame, stream
/// end, or transport error), otherwise `Flow::Continue`.
pub fn handle_frame(
    incoming: Option<Result<Message, axum::Error>>,
    hub: &Hub,
    room: &str,
    id: ClientId,
) -> Flow {
    match incoming {
        Some(Ok(Message::Text(text))) => {
            let data = text.to_string();

            match classify(&data) {
                Ok(Signal::Relay) => hub.broadcast(room, id, data),
                Ok(Signal::Unsupported(other)) => {
                    println!("Client {} sent unsupported message: {:?}", id, other);
                }
                Err(error) => {
                    println!("Invalid JSON from client {}: {}", id, error);
                }
            }

            Flow::Continue
        }
        Some(Ok(Message::Close(_))) | None => Flow::Stop,
        Some(Ok(_)) => Flow::Continue, // Ignore binary, ping and pong messages.
        Some(Err(error)) => {
            println!("WebSocket error for client {}: {}", id, error);
            Flow::Stop
        }
    }
}
```

| Line | Code | What it means | Go comparison |
|---|---|---|---|
| `signal.rs:6–11` | `pub enum Signal { Relay, Unsupported(Option<String>) }` | Sum type: a frame is either worth relaying or not. | Interface + type switch, but exhaustive at compile time. |
| `signal.rs:15–23` | `pub fn classify(json: &str) -> Result<Signal, serde_json::Error>` | Parses JSON and matches on `value["type"]`. `offer`/`answer`/`candidate` → `Relay`; anything else → `Unsupported`. Renamed `classify_signal` → `classify`. | `json.Unmarshal` then a type-assert + switch on the `type` string. |
| `signal.rs:27–30` | `pub enum Flow { Continue, Stop }` | Whether `handle_socket` should keep looping or break out. | A boolean or sentinel, but named and exhaustive. |
| `signal.rs:36–65` | `pub fn handle_frame(incoming, hub, room, id) -> Flow` | Matches on the frame: relay `Signal::Relay`, log unsupported/invalid, stop on close/stream-end/error, ignore binary/ping/pong. Renamed `handle_incoming` → `handle_frame`. | A `switch` on the WebSocket message type with a `continue`/`break` decision. |

**Why split it out?** The old `select!` arm crammed JSON parsing, type
matching, logging, and broadcast into four nested `match`es. Now the select
arm is just `if handle_frame(...) == Flow::Stop { break; }`, and the
classification logic is a pure function you can unit-test without a WebSocket
or a hub.

---

## 8. `handle_socket` (`web.rs:51–113`)

This is the heart of the server. It registers the client, sends lifecycle
events, then runs one `loop { tokio::select! { ... } }` that fuses the
reader and writer into a single task (Go would use two goroutines plus a
select).

### Setup (`web.rs:51–78`)

```rust
pub async fn handle_socket(socket: WebSocket, hub: Arc<Hub>, room: String) {
    let id = hub.next_id();

    // Queue of messages waiting to be sent to this client's browser.
    let (to_client_tx, mut to_client_rx): (super::hub::Sender, _) =
        tokio::sync::mpsc::unbounded_channel::<String>();

    // Register the client.
    let count = hub.add(&room, id, to_client_tx.clone());

    println!("Client {} joined room '{}' ({} peers)", id, room, count);

    // Notify this client.
    hub.send_event(&to_client_tx, "joined");

    // Notify existing clients.
    if count > 1 {
        hub.broadcast(
            &room,
            id,
            serde_json::json!({"type": "peer-joined"}).to_string(),
        );

        hub.send_event(&to_client_tx, "peer-present");
    }

    // Split WebSocket into independent reader/writer halves.
    let (mut ws_sender, mut ws_receiver) = socket.split();
```

| Line | Code | What it means | Go comparison |
|---|---|---|---|
| `web.rs:51` | `pub async fn handle_socket(socket: WebSocket, hub: Arc<Hub>, room: String)` | Takes ownership of `socket`, `hub` (clone of the `Arc`), `room`. | A handler func; `Arc<Hub>` is like passing `*Hub` but with ref counting. |
| `web.rs:52` | `let id = hub.next_id();` | Allocate unique `ClientId`. | Atomic counter increment. |
| `web.rs:55–56` | `let (to_client_tx, mut to_client_rx): (super::hub::Sender, _) = ...` | Per-client queue: `to_client_tx` sends into the queue, `to_client_rx` receives from it. The hub keeps a clone of `to_client_tx` so other clients can queue messages for us. Type is `Sender` (renamed from `ClientSender`); channel is fully qualified `tokio::sync::mpsc`. | `to_client_tx := make(chan string)`; hub holds a clone. `mut` because receiving advances internal state. |
| `web.rs:59` | `let count = hub.add(&room, id, to_client_tx.clone());` | Register; clone `to_client_tx` so the hub keeps a sender while we keep `to_client_tx` too. | Passing the channel to the hub; both sides hold a reference. |
| `web.rs:61` | `println!(...)` | Macro with format string. Note: `println!` can panic on write error; fine for a demo server. | `fmt.Printf` / `log.Printf` |
| `web.rs:64` | `hub.send_event(&to_client_tx, "joined");` | Send `{"type": "joined"}` to ourselves via the queue. | Writing to our own channel. |
| `web.rs:67–75` | `if count > 1 { broadcast peer-joined; send_event peer-present; }` | Tell others a new peer arrived; tell ourselves someone else is here. | Same fan-out as the Go server in 02. |
| `web.rs:78` | `let (mut ws_sender, mut ws_receiver) = socket.split();` | Split the WebSocket into independent send/receive halves so we can use them in `select!`. | In Go you'd read and write the same `conn` from two goroutines. |

### The select loop (`web.rs:80–101`)

```rust
    // Wait for the next event from either the browser or the outgoing queue.
    loop {
        tokio::select! {

            // Browser -> server: a frame arrived from the browser.
            frame = ws_receiver.next() => {
                if handle_frame(frame, &hub, &room, id) == Flow::Stop {
                    break;
                }
            }

            // Server -> browser: a queued message is ready to send.
            queued = to_client_rx.recv() => {
                let Some(message) = queued else {
                    break;
                };
                if ws_sender.send(axum::extract::ws::Message::Text(message.into())).await.is_err() {
                    break;
                }
            }
        }
    }
```

| Line(s) | Code | What it means | Go comparison |
|---|---|---|---|
| `web.rs:81` | `loop {` | Infinite loop. | `for {` |
| `web.rs:82` | `tokio::select! { ... }` | Wait on multiple async channels; whichever completes first runs its branch. | `select { case ... }` — but async-aware; branches are async blocks. |
| `web.rs:86` | `if handle_frame(frame, &hub, &room, id) == Flow::Stop { break; }` | Delegate the whole incoming-frame decision to `handle_frame`; break when it returns `Flow::Stop`. Renamed `handle_incoming` → `handle_frame`. | A helper that returns `continue`/`break`. |
| `web.rs:93` | `let Some(message) = queued else { break; }` | `let...else`: if the channel closed (`None`), exit; otherwise bind `message`. | `case message, ok := <-ch; if !ok { break }` |
| `web.rs:96` | `if ws_sender.send(axum::extract::ws::Message::Text(message.into())).await.is_err() { break; }` | Wrap as text frame, `.await` the async send, break if socket closed. `message.into()` converts `String` → `Message::Text`. `axum::extract::ws::Message` fully qualified since `web.rs` imports `WebSocket`, `WebSocketUpgrade` but not `Message`. | `conn.WriteMessage(TextMessage, []byte(message))` with error check |

**`select!` vs goroutines**: Go would spawn two goroutines (reader loop,
writer loop) sharing the connection. Rust fuses them into one `select!`
task because `mpsc` + socket split make that safe and avoids cross-task
synchronization. The downside: `select!` can drop the *other* branch's
future when one completes (cancellation safety), which is fine here because
we `break` out of the outer `loop` anyway, restarting `select!` fresh.

### Cleanup (`web.rs:103–113`)

```rust
    // Clean up when the connection ends.
    hub.remove(&room, id);

    hub.broadcast(
        &room,
        id,
        serde_json::json!({"type": "peer-left"}).to_string(),
    );

    println!("Client {} left room '{}'", id, room);
```

| Line(s) | Code | What it means | Go comparison |
|---|---|---|---|
| `web.rs:104` | `hub.remove(&room, id);` | Deregister; drop empty room. | `delete(h.rooms[room], id)` |
| `web.rs:106–110` | `hub.broadcast(... "peer-left" ...)` | Tell remaining peers we're gone. | Same fan-out |
| `web.rs:112` | `println!(...)` | Log departure. | `log.Printf` |

---

## 9. `app`, `main`, and `lib` (`web.rs:115–121`, `main.rs:1–15`, `lib.rs:1–4`)

After the refactor the router-building lives in `web.rs:app`, the binary
entry point is a thin `main`, and `lib.rs` just declares modules.

### `app(hub)` — `web.rs:115–121`

```rust
/// Build the application router with the given hub as shared state.
pub fn app(hub: Arc<Hub>) -> Router {
    Router::new()
        .route("/ws", get(websocket_handler))
        .fallback_service(get(super::assets::static_handler))
        .with_state(hub)
}
```

| Line | Code | What it means | Go comparison |
|---|---|---|---|
| `web.rs:116` | `pub fn app(hub: Arc<Hub>) -> Router` | Factory that builds the axum router with `hub` as shared state. | `func app(hub *Hub) *http.ServeMux` |
| `web.rs:117–120` | `Router::new().route(...).fallback_service(...).with_state(hub)` | Build the axum router: `/ws` → `websocket_handler`, everything else → serve embedded assets via `static_handler`, attach `hub` as state. | `mux := http.NewServeMux(); mux.HandleFunc("/ws", ...); mux.Handle("/", http.FileServer(...))` |
| `web.rs:118` | `.route("/ws", get(websocket_handler))` | Route GET `/ws` to the handler. | `mux.HandleFunc("/ws", handler)` |
| `web.rs:119` | `.fallback_service(get(static_handler))` | Serve files compiled into the binary via `include_dir` for unmatched routes. Runs from any directory (assets embedded at compile time). Fully qualified `super::assets::static_handler` since `web.rs` imports its own items. | `http.FileServer(http.Dir("static"))` |
| `web.rs:120` | `.with_state(hub)` | Make `hub` available to extractors as `State<Arc<Hub>>`. | Closing over `hub` in handlers; axum passes it via request state. |

### `main` — `main.rs:1–15`

```rust
use std::sync::Arc;

use signaling_rust::{hub::Hub, web::app};

#[tokio::main]
async fn main() {
    let hub = Arc::new(Hub::new());
    let app = app(hub);

    let listener = tokio::net::TcpListener::bind("0.0.0.0:8080").await.unwrap();

    println!("Rust signaling server listening on :8080");

    axum::serve(listener, app)
        .await
        .unwrap();
}
```

| Line(s) | Code | What it means | Go comparison |
|---|---|---|---|
| `main.rs:1` | `use std::sync::Arc;` | Atomic reference-counted pointer for sharing `Hub` across tasks. | Shared pointer implicit in Go; explicit here. |
| `main.rs:3` | `use signaling_rust::{hub::Hub, web::app};` | Import from the library crate the binary depends on (`Cargo.toml` package name `signaling_rust`). | Importing from an internal Go package. |
| `main.rs:5` | `#[tokio::main]` | Attribute macro: sets up the Tokio async runtime and runs `async fn main` on it. | Go has a built-in runtime; Rust needs an explicit one (`tokio`). |
| `main.rs:6` | `async fn main() {` | Async entry point. | `func main()` — but body can `.await`. |
| `main.rs:7` | `let hub = Arc::new(Hub::new());` | Wrap `Hub` in an atomically reference-counted pointer so multiple tasks can share it. | `hub := &Hub{}` (shared pointer implicit); Rust makes sharing explicit via `Arc`. |
| `main.rs:8` | `let app = app(hub);` | Build the router once, with `hub` as state. | Building the mux once before serving. |
| `main.rs:10` | `tokio::net::TcpListener::bind("0.0.0.0:8080").await.unwrap()` | Bind to port 8080 on all interfaces. `.await` the async bind; `unwrap()` panics on failure. | `net.Listen("tcp", ":8080")` + `if err != nil` |
| `main.rs:12` | `println!(...)` | Startup log. | `log.Printf` |
| `main.rs:14–16` | `axum::serve(listener, app).await.unwrap()` | Serve forever. | `http.Serve(listener, mux)` |

### `lib.rs` — `lib.rs:1–4`

```rust
pub mod assets;
pub mod hub;
pub mod signal;
pub mod web;
```

Just four `pub mod` declarations; no logic. The crate name (`signaling_rust`)
comes from `Cargo.toml`, which is why `main.rs` can `use signaling_rust::{...}`.

**`unwrap()`**: Rust's `unwrap()` panics if the `Result` is `Err`. Go's
equivalent is `log.Fatalf` on error. `main` uses `unwrap()` at startup
points (bind, serve) where failure should stop the server; in production
you'd propagate errors with `?` or match on `Err`.

---

## 10. Ownership map: one message end to end

Trace a chat message from Peer A's browser to Peer B's browser:

| Step | Code | What happens to ownership |
|---|---|---|
| Browser A sends JSON text | `ws_receiver.next()` → `Some(Ok(axum::extract::ws::Message::Text(text)))` (`web.rs:85`) | `text` is an owned `String` moved out of the `Message` enum. |
| Peer B parse | `serde_json::from_str::<Value>(&data)` | Borrows `data`; produces an owned `Value`. |
| Relay decision | `hub.broadcast(&room, id, data)` (`hub.rs:76`) | `data` (the `String`) **moves** into `broadcast`. `add`/`broadcast` take `&self` (borrow) but `message: String` by value. |
| Inside `broadcast` | `tx.send(message.clone())` per recipient (`hub.rs:80`) | `message.clone()` duplicates the string bytes so each recipient gets an independent copy; the last recipient still consumes the clone. |
| Queued | channel stores `String` | The `mpsc` channel owns each queued `String` until received. |
| Peer B's writer | `to_client_rx.recv()` → `Some(message)`; `ws_sender.send(axum::extract::ws::Message::Text(message.into())).await` (`web.rs:96`) | `message` moves out of the queue; `.into()` converts `String` → `Message::Text`; sent over the socket. |
| Browser B receives | — | WebSocket frame delivered. |

Contrast with Go: a Go `chan string` holds a string header (pointer + len); both sender and receiver share the backing bytes. Rust moves the `String` (heap allocation + len/capacity) so only one owner exists at any time; `.clone()` is required explicitly when you want multiple owners.

---

## 11. Error handling across the server

| Situation | Code (location) | What happens | Go analog |
|---|---|---|---|
| Mutex lock poisoned | `.lock().unwrap()` (`hub.rs:35`, `hub.rs:46`, `hub.rs:59`) | Panics (process dies). | `sync.Mutex` never fails to lock; no equivalent. |
| JSON parse fails | `Err(error) => { println!(...) }` (`signal.rs:51`) | Logged; connection stays open. | `if err != nil { log.Printf(...); continue }` |
| WebSocket send fails | `.await.is_err() { break; }` (`web.rs:96`) | Exit the loop; cleanup runs. | `if err := conn.WriteMessage(...); err != nil { break }` |
| Port already in use | `.bind(...).await.unwrap()` (`main.rs:10`) | Panic; server exits. | `if err := net.Listen(...); err != nil { log.Fatal(err) }` |
| Channel send fails | `let _ = tx.send(...)` (`hub.rs:80`, `hub.rs:91`) | Silently ignored (`_` discards the `Result`). | No direct equivalent; Go channels don't report send failures to the sender except panics on closed channels. |
| Static asset missing | `(StatusCode::NOT_FOUND, "not found").into_response()` (`assets.rs:43`) | Return HTTP 404. | `http.NotFound` / 404 handler |
| Invalid room query | `validate_room` returns `Err` → 400 (`web.rs:27–29`) | Return HTTP 400 without upgrading the socket. | `http.Error(w, ..., 400)` |

`let _ =` means "I know this might fail and I don't care." In Go you'd
write `_ = ...` or simply not check. Note this is a demo; production code
would propagate errors with `?` or handle them explicitly.

---

## 12. Quick syntax reference

Line references use `file:line` form, relative to `src/` (e.g. `hub.rs:35` is `src/hub.rs:35`), since the code now lives across `main.rs`, `hub.rs`, `signal.rs`, `web.rs`, and `assets.rs`. Representative sites are cited rather than every occurrence.

| Syntax | Where | Meaning | Go analog |
|---|---|---|---|
| `let x = v` | everywhere | Bind immutable variable `x` to `v`. | `x := v` but immutable. |
| `let mut x = v` | `hub.rs:35`, `hub.rs:46`, `hub.rs:61` | Bind mutable variable (the lock guard / recipients vec). | `x := v` (Go vars are mutable). |
| `&T` | `&self`, `&str` | Borrow a reference (read-only, shared). | Pointer / string. |
| `&mut T` | `rooms.get_mut` | Borrow mutably (exclusive access). | Pointer you can write through. |
| `move \|args\| body` | `web.rs:44` | Closure that takes ownership of captures. | Goroutine capturing by value explicitly. |
| `match v { ... }` | `signal.rs:18`, `signal.rs:42` | Exhaustive pattern match on an enum/value. | `switch` with mandatory `default`. |
| `Some(x) \|\| None` | `signal.rs:58` | Or-pattern: match either case. | No direct equivalent; two `case`s. |
| `Option<T>` | `get(room)`, `recv()` | Value may be absent: `Some(T)` or `None`. | Pointer that may be `nil`, or `bool, ok` idiom. |
| `Result<T, E>` | `lock()`, `send()` | Success or error: `Ok(T)` or `Err(E)`. | `(T, error)` return. |
| `.unwrap()` | `hub.rs:35`, `hub.rs:46`, `hub.rs:59`, `assets.rs:42`, `main.rs:10`, `main.rs:14` | Extract value from `Option`/`Result`, panic if `None`/`Err`. | `log.Fatal` on error, or direct use assuming non-nil. |
| `let _ =` | `hub.rs:80`, `hub.rs:91` | Discard a `Result` intentionally. | Ignoring an error return. |
| `#[attr]` | `web.rs:18`, `main.rs:5` | Attribute: metadata / code generation. | No equivalent; closest is `//go:generate` (different purpose). |
| `.await` | `web.rs:96`, `main.rs:10`, `main.rs:14` | Suspend until async operation completes. | Blocking channel op / I/O (but non-blocking to the runtime). |
| `impl T` | `hub.rs:21` | Implement methods for type `T`. | Methods on `*T`. |
| `Self` | `hub.rs:22–23` | Alias for the type in `impl`. | The type itself. |
| `enum` | `Message::Text(...)`, `Ok`/`Err`, `Some`/`None`, `Signal`, `Flow` | Sum type: one of several variants. | Interface + type switch, but exhaustive at compile time. |
| `mod` / `use super::*` | `assets.rs:48`, `assets.rs:49`, `hub.rs:102`, `hub.rs:103`, `signal.rs:68`, `signal.rs:70`, `web.rs:124`, `web.rs:125` | `mod tests` defines a submodule; `use super::*` imports every item from the parent module, including private ones such as `Hub.rooms` (used by its own tests). | `package tests` in a separate `_test.go` file; unexported names accessible because same package. |
| `#[cfg(test)]` | `assets.rs:47`, `hub.rs:101`, `signal.rs:67`, `web.rs:123` | Compiles the module only under `cargo test`; excluded from normal builds. | `*_test.go` files only build during `go test`. |
| `#[test]` / `#[tokio::test]` | `assets.rs:61`, `assets.rs:87` | Marks a test function. Plain `#[test]` runs sync; `#[tokio::test]` spins up a Tokio runtime so async bodies may `.await`. | `func TestXxx(t *testing.T)` — discovered by name prefix. |
| `assert!` / `assert_eq!` | `assets.rs:68`, `signal.rs:99` | Macros that panic (caught per-test by the harness) if the condition / equality fails. | `if !cond { t.Fatal(...) }` / `if got != want { t.Errorf(...) }`. |
| `.parse()` | `assets.rs:89` (also `assets.rs:102`, `assets.rs:115`) | Parses a string via `FromStr`; the target type is usually inferred from context (`let uri: Uri = "/".parse().unwrap();`). Write `::<T>` (turbofish) only when inference needs help. | `url.Parse(...)`. |
| `use http_body_util::BodyExt as _` | `web.rs:127`, `assets.rs:50` | Imports only the trait so its methods (`.collect()`) are in scope, without binding a name; `_` discards the import name. | No equivalent; Go trait-like behavior needs an interface type. |

---
---

## 13. Embedded static assets & tests

The server embeds `static/` at compile time (`static STATIC_DIR: Dir = include_dir!("static")` at `assets.rs:10`) and serves it through `static_handler` (`assets.rs:24–45`). After `app`, four inline `#[cfg(test)]` modules — one per source file — verify both the embedding and the handlers end to end: **32 tests pass** under `cargo test` (6 `assets` + 8 `hub` + 11 `signal` + 7 `web`).

### 13a. Code under test

| Item | Lines | What it does | Go comparison |
|---|---|---|---|
| `static STATIC_DIR: Dir = include_dir!("static")` | `assets.rs:10` | Embeds the entire `static/` tree into the binary at compile time. `STATIC_DIR` is a `pub static` global you can query with `.get_file(path)`. | `//go:embed static` plus an `embed.FS` you query with `ReadFile`. |
| `content_type(path)` | `assets.rs:12–22` | Extension → MIME string (`text/html`, `application/javascript`, …), defaulting to `application/octet-stream`. | `mime.TypeByExtension(filepath.Ext(path))`. |
| `static_handler(uri)` | `assets.rs:24–45` | Async axum request handler: strips the leading `/`, maps `/` → `index.html`, looks up the file in `STATIC_DIR`, and returns a 200 with the right content type or a 404. | `http.FileServer(http.Dir("static"))` plus an `index.html` fallback you'd write yourself. |

`app` wires it in with `.fallback_service(get(super::assets::static_handler))` (`web.rs:119`) — unmatched routes (everything except `/ws`) fall through to this handler.

### 13b. Test module scaffolding

Tests are no longer one big module at the bottom of `main.rs`. Each source file carries its own inline `#[cfg(test)] mod tests`:

| File | Tests | Lines |
|---|---|---|
| `assets.rs` | 6 | `assets.rs:47–119` |
| `hub.rs` | 8 | `hub.rs:101–205` |
| `signal.rs` | 11 | `signal.rs:67–256` |
| `web.rs` | 7 | `web.rs:123–214` |

| Lines | Code | What it means | Go comparison |
|---|---|---|---|
| `#[cfg(test)]` | `assets.rs:47`, `hub.rs:101`, `signal.rs:67`, `web.rs:123` | Attribute gating: compile this module only under `cargo test`. Normal `cargo build` excludes it entirely. | `*_test.go` files only build during `go test`. |
| `mod tests { ... }` | `assets.rs:48`, `hub.rs:102`, `signal.rs:68`, `web.rs:124` | Defines a submodule named `tests` inside the crate. | A separate test package (`package tests_test`), but here each is inline in its source file. |
| `use super::*;` | `assets.rs:49`, `hub.rs:103`, `signal.rs:70`, `web.rs:125` | Imports every item from the parent module — including **private** ones such as `Hub.rooms` (used by `hub.rs` tests). Tests live in the same logical package, so privacy doesn't block them. | Same-package `*_test.go` accessing unexported names. |
| extra import | `signal.rs:69` | `signal`'s tests also `use super::super::hub::Hub;` to reach `Hub` two levels up. | N/A — Go test files in the same package import directly. |
| `#[test]` | throughout | Attribute marking a synchronous test function. | `func TestXxx(t *testing.T)` — Rust tests are found by attribute, not by `Test` name prefix. |
| `#[tokio::test]` | throughout | Attribute marking an **async** test; the attribute spins up a Tokio runtime so the body may `.await`. | No direct equivalent; async tests need an executor. |
| `body_to_string` helper | `assets.rs:52`, `web.rs:130` | Duplicated async helper in both test modules that need to read an axum response body. | A small shared test helper you'd write yourself. |
| `use http_body_util::BodyExt as _` | `assets.rs:50`, `web.rs:127` | Imports only the trait so `.collect()` is in scope without binding a name (`_` discards the import name). | No equivalent; Go trait-like behavior needs an interface type. |
| `tower::ServiceExt as _` | `web.rs:128` | Brings `.oneshot()` into scope so tests can drive the router with a synthetic request. | `httptest.NewRecorder` + handler call. |

### 13c. Test walkthrough (in file order)

**`assets.rs`**

| Test | Lines | What it checks | Go equivalent |
|---|---|---|---|
| `embedded_static_contains_index_html` | `assets.rs:61–69` | `STATIC_DIR.get_file("index.html")` returns `Some`, contents non-empty, contains `<!DOCTYPE html>`. | `fs.ReadFile("static/index.html")` ok, non-empty, contains `<!DOCTYPE html>`. |
| `embedded_static_contains_app_js` | `assets.rs:71–77` | `STATIC_DIR.get_file("app.js")` returns `Some` with non-empty contents. | `fs.ReadFile("static/app.js")` succeeds and is non-empty. |
| `content_type_matches_extension` | `assets.rs:80–85` | Four `assert_eq!` cases: `.html`, `.js`, `.css`, unknown → `application/octet-stream`. | Table-driven `if got != want { t.Errorf(...) }`. |
| `static_handler_serves_index_html_for_root` | `assets.rs:87–98` | `GET /` → 200, `Content-Type: text/html; charset=utf-8`, body contains `<!DOCTYPE html>`. | `httptest.NewRecorder` + handler, check `Code == 200`, content type, body. |
| `static_handler_serves_app_js` | `assets.rs:100–111` | `GET /app.js` → 200, JavaScript MIME type, non-empty body. | Same recorder pattern. |
| `static_handler_returns_404_for_missing` | `assets.rs:113–118` | `GET /does-not-exist.txt` → 404. | Same recorder pattern, expect `Code == 404`. |

**`hub.rs`**

| Test | Lines | What it checks | Go equivalent |
|---|---|---|---|
| `next_id_starts_at_one_and_increments` | `hub.rs:106–113` | `Hub::new()` hands out `ClientId` values `1`, then `2`. | Atomic counter increment. |
| `add_returns_number_of_clients_in_room` | `hub.rs:115–122` | First client added to a room reports `1` peer; a second reports `2`. | `len(h.rooms[room])` after insert. |
| `broadcast_skips_sender_and_other_rooms` | `hub.rs:124–142` | A broadcast in `room-a` from client A reaches client B in the same room, but not sender A nor client C in `room-b`. | Fan-out with sender filter. |
| `broadcast_reaches_all_other_clients_in_room` | `hub.rs:144–162` | A broadcast in `room-a` from client A reaches both B and C in the same room; sender A gets nothing. | Fan-out to every other member. |
| `broadcast_to_room_with_no_clients_is_noop` | `hub.rs:164–174` | Broadcasting to an empty room panics nowhere and delivers to no one. | No-op fan-out. |
| `remove_last_client_deletes_empty_room` | `hub.rs:176–186` | Removing the only client deletes the room key from the `Rooms` map. | `delete(h.rooms, room)` when empty. |
| `remove_unknown_room_is_noop` | `hub.rs:188–195` | Removing from a nonexistent room is a safe no-op. | `delete` on missing key is a no-op in Go. |
| `send_event_sends_type_only_json` | `hub.rs:197–204` | `send_event(&tx, "joined")` delivers `{"type":"joined"}` — no `data` field. | Writing `{"type":"joined"}` to the client's channel. |

**`signal.rs`**

| Test | Lines | What it checks | Go equivalent |
|---|---|---|---|
| `classify_relays_offer_answer_and_candidate` | `signal.rs:73–87` | `offer`, `answer`, `candidate` all classify as `Signal::Relay`. | Type switch on `msg.Type`. |
| `classify_reports_unsupported_type` | `signal.rs:89–95` | `{"type":"hello"}` classifies as `Signal::Unsupported(Some("hello"))`. | Default case in a type switch. |
| `classify_reports_missing_or_non_string_type` | `signal.rs:97–104` | `{}` and `{"type":123}` classify as `Signal::Unsupported(None)`. | Type assertion failing. |
| `classify_rejects_invalid_json` | `signal.rs:106–109` | `not json` returns `Err`. | `json.Unmarshal` returning an error. |
| `handle_frame_relays_offer_to_peers` | `signal.rs:111–131` | A text `offer` is broadcast to peers; returns `Flow::Continue`. | Handling a WebSocket message and fanning out. |
| `handle_frame_relays_answer_and_candidate_to_peers` | `signal.rs:133–166` | `answer` and `candidate` are both broadcast; FIFO order preserved. | Multiple `case` arms in a select. |
| `handle_frame_ignores_unsupported_text` | `signal.rs:168–188` | `{"type":"hello"}` is logged but not broadcast; returns `Flow::Continue`. | Logging and continuing. |
| `handle_frame_ignores_invalid_json` | `signal.rs:190–210` | Invalid JSON is logged but not broadcast; returns `Flow::Continue`. | Logging and continuing. |
| `handle_frame_stops_on_close_frame` | `signal.rs:212–223` | A close frame returns `Flow::Stop`. | `case err == io.EOF` / close handling. |
| `handle_frame_stops_on_stream_end` | `signal.rs:225–233` | `None` (stream ended) returns `Flow::Stop`. | Channel closed / context done. |
| `handle_frame_ignores_binary_frame` | `signal.rs:235–255` | A binary frame is ignored; returns `Flow::Continue`. | `default:` case ignoring non-text. |

**`web.rs`**

| Test | Lines | What it checks | Go equivalent |
|---|---|---|---|
| `validate_room_rejects_empty_and_too_long` | `web.rs:139–144` | Empty and 65-byte rooms are rejected. | `if room == "" || len(room) > 64 { 400 }`. |
| `validate_room_accepts_valid_room` | `web.rs:146–150` | A 64-byte room is accepted. | Boundary `len == 64` OK. |
| `ws_missing_room_returns_400` | `web.rs:152–162` | `GET /ws` with no `room` → 400. | `httptest` request, expect `Code == 400`. |
| `ws_empty_room_returns_400` | `web.rs:164–174` | `GET /ws?room=` → 400. | Same recorder pattern. |
| `ws_too_long_room_returns_400` | `web.rs:176–187` | `GET /ws?room=<65 chars>` → 400. | Same recorder pattern. |
| `root_serves_index_html` | `web.rs:189–201` | `GET /` → 200, body contains `<!DOCTYPE html>`. | `httptest.NewRecorder` + `app`. |
| `missing_asset_returns_404` | `web.rs:203–213` | `GET /does-not-exist.txt` → 404. | Same recorder pattern. |

**Details worth noting:**

- `get_file` returns `Option<&File>` — `.expect("index.html should be embedded")` unwraps and panics with a message if `None`. In Go you'd write `if err != nil { t.Fatal(...) }` instead.
- `contents()` gives `&[u8]`; `String::from_utf8_lossy` converts to a lossy UTF-8 string (`string(b)` in Go).
- `resp.headers()[header::CONTENT_TYPE]` indexes the header map by the `CONTENT_TYPE` constant and compares to the expected string literal — Go's `resp.Header().Get("Content-Type")` does the same thing with less ceremony.
- The async tests (`static_handler_*`, `ws_*`, `root_*`, `missing_asset_*`) need `#[tokio::test]` because they `.await` an async function or `oneshot`.
- `body_to_string` reads the axum response body: `use http_body_util::BodyExt as _` imports the `BodyExt` trait so `.collect()` is in scope without binding a name (`_` discards the import name); `into_body().collect().await` drains the stream (`io.ReadAll` in Go); `to_bytes()` gives the bytes; `from_utf8_lossy` converts to string. It's duplicated in `assets.rs:52` and `web.rs:130` because each test module is its own scope.
- `assert_eq!` uses `Debug` formatting on failure, so you see both values — like `t.Errorf("got %v, want %v", got, want)`.
- The extracted helpers (`classify`, `handle_frame`, `Hub` methods, `validate_room`) each have focused unit tests; the `web`/`assets` router tests are end-to-end characterization tests for the `select!` loop and static serving.

### 13d. Running the tests

From `03-signaling-rust/`:

```bash
cargo test
cargo test --release
```

Output: `test result: ok. 32 passed; 0 failed`. Each test module compiles to its own test binary under `target/debug/deps/`, run once and then discarded — nothing is left in the repo but source (per the build-artifact rule, `target/` is ignored).

---

## How this maps to `02-signaling-go`

If you've read chapter 02, the differences are:

| | `02-signaling-go` | `03-signaling-rust` |
|---|---|---|
| Language | Go | Rust 2024 |
| Web framework | `coder/websocket` (raw WS) | `axum 0.8` (WS + HTTP router) |
| Async | goroutines + `select` | Tokio runtime + `async`/`.await` + `select!` |
| Shared state | `sync.Mutex` + map | `Arc<Hub>` where `Hub` holds `rooms: Mutex<Rooms>`; type aliases `ClientId`, `Sender`, `RoomClients`, `Rooms` live in `src/hub.rs` |
| Channels | none (direct WS broadcast) | `mpsc::unbounded_channel` per client |
| Static assets | `//go:embed static` | `include_dir` v0.7 compiled into the binary (runs from any directory) |
| Signaling bus | Embedded NATS per-room subjects | Direct in-memory hub broadcast |
| Binary | Single Go binary, runs anywhere | Rust binary; runs anywhere (assets embedded at compile time) |

The client (`static/app.js`) is intentionally identical to chapter 02 —
only the server language changed. The browser can't tell the difference.

---

## Check your understanding

1. Why does `next_id` use `&self` instead of `&mut self`?
   <details><summary>Answer</summary>Because `AtomicU64` mutates its interior atomically without needing exclusive access to the whole `Hub`. This is interior mutability.</details>
2. What happens if two browsers send an offer at the same time?
   <details><summary>Answer</summary>`broadcast` locks the rooms map to snapshot the recipient senders, then sends outside the lock. Both offers are queued in each recipient's `mpsc` channel and delivered in order per channel.</details>
3. Why does `add` call `room.to_string()`?
   <details><summary>Answer</summary>`room` is `&str` (a borrowed view), but the map key type is owned `String`. `.to_string()` clones the bytes into an owned value the map can keep.</details>
4. What does `move` on `web.rs:44` capture, and why?
   <details><summary>Answer</summary>`hub` and `room` are moved into the closure because the closure runs later (when the WebSocket upgrades), potentially after `websocket_handler` returns.</details>
5. Translate `Hub::add` into Go in one function signature.
   <details><summary>Answer</summary>`func (h *Hub) add(room string, id uint64, tx chan<- string) int` — plus a `sync.Mutex` around the maps, locked inside. In Rust the alias is `fn add(&self, room: &str, id: ClientId, tx: Sender) -> usize` (`hub.rs:34`).</details>
6. Why does `broadcast` clone `message` per recipient?
   <details><summary>Answer</summary>`String` moves on send; cloning gives each recipient an independent copy so ownership isn't consumed by the first `tx.send`.</details>
7. What replaces Go's `select { case ... }` here?
   <details><summary>Answer</summary>`tokio::select! { ... }` around `ws_receiver.next()` (from browser) and `to_client_rx.recv()` (to browser).</details>
8. Where would a real app replace `.unwrap()`?
   <details><summary>Answer</summary>At startup (bind, serve) you'd return a `Result` from `main` or match on `Err`; in the hot path (JSON parse, WS send) you already handle errors explicitly instead of unwrapping.</details>
9. Why can a test module call `STATIC_DIR` and `static_handler` directly?
   <details><summary>Answer</summary>They're `pub` items in `assets.rs`, and each file's `#[cfg(test)] mod tests` uses `use super::*` to bring the parent module's items (public and private) into scope — just like a same-package `*_test.go` file in Go can access unexported names. Tests now live per file (`assets`, `hub`, `signal`, `web`), not in one big module.</details>
10. When do you need `#[tokio::test]` instead of `#[test]`?
   <details><summary>Answer</summary>When the test body `.await`s an async function. `#[tokio::test]` spins up a Tokio runtime; plain `#[test]` runs a synchronous function with no async context.</details>
11. Why is `main.rs` so thin, and what does `lib.rs` do?
   <details><summary>Answer</summary>`lib.rs` just declares the four `pub mod`s (`assets`, `hub`, `signal`, `web`); `web.rs:app` builds the router; `main.rs` only wires `Hub` → `app` → `TcpListener` → `axum::serve`. Keeping the server logic in the library crate makes it testable without spinning up the TCP server.</details>
12. What does `validate_room` do, and where is it called?
   <details><summary>Answer</summary>`web.rs:validate_room` rejects an empty or >64-byte room by returning an HTTP 400 `Response`. `websocket_handler` (`web.rs:40`) calls it before upgrading the WebSocket, so invalid rooms never open a socket.</details>