# Learning Rust — `03-signaling-rust/src/main.rs` line by line

This guide walks through **every line** of `src/main.rs` (441 lines).
It assumes you know Go well but have never written Rust. Where a Rust
concept has a Go analog, it's shown side by side.

Read it with `src/main.rs` open next to this file; line numbers match the
source. Sections follow the file top to bottom.

---

## Table of contents

1. [Rust for Go programmers — mental model](#1-rust-for-go-programmers-mental-model)
2. [Lines 1–23 — imports](#2-lines-1-23-imports)
3. [Lines 29–37 — type aliases and `struct Hub`](#3-lines-29-37-type-aliases-and-struct-hub)
4. [Lines 39–111 — `impl Hub` (all six methods plus `recipients`)](#4-lines-39-111-impl-hub-all-six-methods-plus-recipients)
5. [Lines 117–120 — `ConnectParams`](#5-lines-117-120-connectparams)
6. [Lines 122–134 — `websocket_handler`](#6-lines-122-134-websocket_handler)
7. [Lines 140–245 — `handle_socket`](#7-lines-140-245-handle_socket)
8. [Lines 294–308 — `main`](#8-lines-294-308-main)
9. [Ownership map: one message end to end](#9-ownership-map-one-message-end-to-end)
10. [Error handling in this file](#10-error-handling-in-this-file)
11. [Quick syntax reference](#11-quick-syntax-reference)
12. [Embedded static assets & tests](#12-embedded-static-assets--tests)

---

## 1. Rust for Go programmers — mental model

Three rules explain 90 % of this file:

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

## 2. Lines 1–23 — imports

```rust
use axum::{
    body::Body,
    extract::{
        ws::{Message, WebSocket, WebSocketUpgrade},
        Query, State,
    },
    http::{header, StatusCode, Uri},
    response::{IntoResponse, Response},
    routing::get,
    Router,
};
use futures_util::{SinkExt, StreamExt};
use include_dir::{include_dir, Dir};
use serde::Deserialize;
use serde_json::json;
use std::{
    collections::HashMap,
    sync::{
        atomic::{AtomicU64, Ordering},
        Arc, Mutex,
    },
};
use tokio::sync::mpsc;
```

| Line(s) | Code | What it means | Go comparison |
|---|---|---|---|
| 1–10 | `use axum::{...}` | Import several items from the `axum` crate. Braces group sibling paths. | `import "github.com/.../axum"` then refer to `axum.Router`; the braces are like importing several exported names from one package. |
| 11 | `use futures_util::{SinkExt, StreamExt}` | Import two *traits* (Rust interfaces). `SinkExt` provides `.send()`, `StreamExt` provides `.next()` / `.recv()`. | Traits ≈ Go interfaces. You import the trait so its methods are in scope. |
| 12 | `use serde::Deserialize` | Import the `Deserialize` trait, used as a derive macro on structs. | Like importing `encoding/json`; but here it's a trait that generates code at compile time. |
| 13 | `use serde_json::json` | Import the `json!` macro for building JSON literals. | Macros don't exist in Go; `json!({...})` is like writing `map[string]any{"type": "..."}` plus `json.Marshal` in one step. |
| 14–23 | `use std::{...}` | Standard library items: `HashMap`, `Arc`, `Mutex`, `AtomicU64`, `Ordering`. | `std` ≈ Go's standard library. `HashMap` = `map[K]V`. |
| 24 | `use tokio::sync::mpsc` | Multi-producer, single-consumer async channels. | `make(chan T)` plus `sync/atomic`-style signaling, but async-aware. |

**Traits** (`Deserialize`, `SinkExt`, `StreamExt`): think of them as Go
interfaces that you opt a type into. `#[derive(Deserialize)]` on line 113
tells the compiler to generate JSON-deserialization code for `ConnectParams`
automatically — like `encoding/json` struct tags, but derived at compile
time instead of via reflection.

**`Body`, `Uri`, `header`** from `axum::http` are used by `static_handler`
to build and inspect HTTP responses; `include_dir` embeds the `static/`
tree into the binary at compile time (Go's `//go:embed` analog).

---

## 3. Lines 29–37 — type aliases and `struct Hub`

```rust
type ClientId = u64;
type ClientSender = mpsc::UnboundedSender<String>;
type RoomClients = HashMap<ClientId, ClientSender>;
type Rooms = HashMap<String, RoomClients>;

struct Hub {
    rooms: Mutex<Rooms>,
    next_client_id: AtomicU64,
}
```

| Line | Code | What it means | Go comparison |
|---|---|---|---|
| 29 | `type ClientId = u64;` | Readable name for the unique client id. Zero-cost alias; `ClientId` is exactly `u64` at runtime. | A plain `uint64` you name for clarity. |
| 30 | `type ClientSender = mpsc::UnboundedSender<String>;` | One end of an async channel; multiple producers, one consumer, no buffer limit. Aliased so the long generic reads as a word. | A `chan string` you can send to but not receive from. |
| 31 | `type RoomClients = HashMap<ClientId, ClientSender>;` | Per-room map: client id → outgoing sender. | `map[uint64]chan<- string` |
| 32 | `type Rooms = HashMap<String, RoomClients>;` | Top-level map: room name → per-room client map. | `map[string]map[uint64]chan<- string` |
| 34–37 | `struct Hub { ... }` | Declares a struct with two fields. | `type Hub struct { ... }` |
| 35 | `rooms: Mutex<Rooms>` | The field's *type* wraps the data in a `Mutex`. You can't touch the map without locking the mutex. The alias keeps the declaration readable instead of spelling out the four-deep generic. | In Go you'd write `rooms map[...]` plus a separate `mu sync.Mutex` field and remember to lock it. Rust ties them together: the mutex *is* the container. |
| 36 | `next_client_id: AtomicU64` | An atomically incremented counter for unique client ids. | `var next uint64` + `sync/atomic` |

Key difference: in Go the mutex is *separate* from the data it guards
(and the compiler won't remind you to lock it). In Rust the `Mutex<T>`
**wraps** `T` — you must lock the mutex to get at the `HashMap` inside,
and the lock guard is automatically released when it goes out of scope
(like `defer mu.Unlock()` but guaranteed by the compiler).

---

## 4. Lines 39–111 — `impl Hub` (all six methods plus `recipients`)

### 4a. Lines 40–45 — `Hub::new`

```rust
impl Hub {
    fn new() -> Self {
        Self {
            rooms: Mutex::new(HashMap::new()),
            next_client_id: AtomicU64::new(1),
        }
    }
}
```

| Line | Code | What it means | Go comparison |
|---|---|---|---|
| 40 | `impl Hub {` | Start an implementation block: methods belonging to `Hub`. | Methods on a named type; Go puts the receiver in the func signature, Rust uses `impl Type`. |
| 41 | `fn new() -> Self {` | Associated function (like a constructor). `Self` = `Hub`. | `func NewHub() *Hub { return &Hub{...} }` |
| 42–45 | `Self { rooms: ..., next_client_id: ... }` | Construct and return. Last expression is the return value; no `return` needed. | `return &Hub{rooms: ..., next: ...}` |
| 43 | `Mutex::new(HashMap::new())` | Wrap an empty `Rooms` map in a mutex. | `&sync.Mutex{}` around a `make(map...)` — but Rust requires the wrapper. |
| 44 | `AtomicU64::new(1)` | Atomic counter starting at 1. | `var next uint64 = 1` accessed via `atomic` package. |

**No `return` keyword:** Rust returns the final expression of a block
(if it doesn't end with `;`). This is idiomatic, like Go's naked `return`
but more common here.

---

### 4b. Lines 47–49 — `Hub::next_id`

```rust
    fn next_id(&self) -> ClientId {
        self.next_client_id.fetch_add(1, Ordering::Relaxed)
    }
```

| Line | Code | What it means | Go comparison |
|---|---|---|---|
| 47 | `fn next_id(&self) -> ClientId` | Method with an immutable receiver (`&self`). Returns `ClientId` (alias for `u64`). | `func (h *Hub) nextID() uint64` |
| 48 | `self.next_client_id.fetch_add(1, Ordering::Relaxed)` | Atomically add 1 and return the *previous* value. | `atomic.AddUint64(&h.next, 1)` then subtract 1, or use a separate counter. |
| 48 | `Ordering::Relaxed` | Memory-ordering hint for the atomic op. | No direct Go equivalent; `sync/atomic` defaults to sequential consistency. |

Note `&self` — the method doesn't need `&mut self` because `AtomicU64`
mutates its interior without needing exclusive access to the `Hub`. This
is **interior mutability**: the data changes through the atomic even
though `self` is shared/immutable. Go would need the receiver to be a
pointer regardless; Rust distinguishes "I only read `Hub` fields" from
"I mutate a field interiorly".

---

### 4c. Lines 51–60 — `Hub::add`

```rust
    fn add(&self, room: &str, id: ClientId, tx: ClientSender) -> usize {
        let mut rooms = self.rooms.lock().unwrap();

        let clients = rooms
            .entry(room.to_string())
            .or_default();

        clients.insert(id, tx);

        clients.len()
    }
```

| Line | Code | What it means | Go comparison |
|---|---|---|---|
| 51–52 | `fn add(&self, room: &str, id: ClientId, tx: ClientSender) -> usize` | `&self` = read-only receiver. `&str` = borrowed string slice (no copy). `id` is `ClientId` (`u64`). `tx` is `ClientSender` and moves into the function by value. | `func (h *Hub) add(room string, id uint64, tx chan<- string) int` |
| 53 | `let mut rooms = self.rooms.lock().unwrap();` | Lock the mutex. `lock()` returns a `LockResult<MutexGuard>`; `unwrap()` panics if the lock is poisoned (rare). The guard `rooms` derefs to the `Rooms` map. | `h.mu.Lock()` / `defer h.mu.Unlock()` — here the guard's drop at end of scope unlocks automatically. `let mut` needed because we mutate the map. |
| 55–56 | `rooms.entry(room.to_string()).or_default()` | Get-or-create the inner `RoomClients` map for `room`. `entry` returns an `Entry` enum; `or_default()` inserts an empty map if absent. | `if clients, ok := h.rooms[room]; !ok { clients = make(...); h.rooms[room] = clients }` |
| 58 | `clients.insert(id, tx);` | Insert the sender channel keyed by client id. `tx` **moves** into the map — `add` can't use `tx` afterward. | Map assignment copies the channel reference; both sides still work. |
| 60 | `clients.len()` | Return value (last expression). | `return len(clients)` |

**`room.to_string()`**: `room` is `&str` (borrowed), but `HashMap` keys are
owned `String`. `.to_string()` clones the data into a new owned `String`.
Go strings are immutable and comparable, so `map[string]...` works directly;
Rust `&str` is a view, so ownership must be established for storage.

---

### 4d. Lines 62–74 — `Hub::remove`

```rust
    fn remove(&self, room: &str, id: ClientId) {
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
| 64 | `let mut rooms = ...lock().unwrap()` | Same lock pattern as `add`. | `h.mu.Lock()` / `defer Unlock()` |
| 65 | `if let Some(clients) = rooms.get_mut(room)` | `get_mut` returns `Option<&mut RoomClients>`. `if let Some` destructures: only enters the body if present, binding `clients`. | `if clients, ok := h.rooms[room]; ok { ... }` |
| 66 | `clients.remove(&id)` | Remove entry by id. `&id` borrows id for the lookup. | `delete(clients, id)` |
| 68–70 | `if clients.is_empty() { rooms.remove(room); }` | Drop the outer room entry when no clients remain. | `if len(clients) == 0 { delete(h.rooms, room) }` |

`if let` is Rust's compact form of Go's comma-ok idiom: handle the `Some`
case inline, ignore the `None` case.

---

### 4e. Lines 75–96 — `Hub::broadcast`

### 4e. Lines 76–101 — `Hub::recipients` and `Hub::broadcast`

`broadcast` is split into two small pieces so each one does a single,
obvious thing: `recipients` snapshots the senders while holding the lock,
and `broadcast` sends outside the lock.

```rust
    // Snapshot the senders of every client in the room except `sender_id`.
    fn recipients(&self, room: &str, sender_id: ClientId) -> Vec<ClientSender> {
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

    // Forward a message to every other client in the room.
    fn broadcast(&self, room: &str, sender_id: ClientId, message: String) {
        // Senders are captured while locked; the lock is released when
        // `recipients` returns.
        let recipients = self.recipients(room, sender_id);

        // No mutex is held while sending messages.
        for tx in recipients {
            let _ = tx.send(message.clone());
        }
    }
```

| Line | Code | What it means | Go comparison |
|---|---|---|---|
| 76–77 | `fn recipients(&self, room: &str, sender_id: ClientId) -> Vec<ClientSender>` | New helper: collect the senders of all room members except `sender_id`, returned as an owned `Vec`. | A helper func returning `[]chan<- string`. |
| 78 | `let rooms = self.rooms.lock().unwrap();` | Lock the rooms map. The guard is dropped when `recipients` returns, so the lock is **not** held while sending. | `h.mu.Lock()` / `defer h.mu.Unlock()` |
| 80 | `if let Some(clients) = rooms.get(room)` | `get(room)` returns `Option<&RoomClients>`; enter the body only if the room exists. | `if clients, ok := h.rooms[room]; ok { ... }` |
| 81–85 | `for (id, tx) in clients { if *id != sender_id { recipients.push(tx.clone()); } }` | Plain `for` loop over the room's clients. `*id` dereferences `&ClientId` to `ClientId`; `tx.clone()` cheaply clones the sender handle (an Arc-like pointer, not a deep copy). | `for id, tx := range clients { if *id != senderId { recipients = append(recipients, tx) } }` |
| 92–93 | `fn broadcast(&self, room: &str, sender_id: ClientId, message: String)` | Takes ownership of `message`. | `message string` — Go strings are cheap to pass; Rust moves ownership unless you borrow (`&str`). |
| 94–95 | `let recipients = self.recipients(room, sender_id);` | Snapshot recipients under the lock; lock released before sending. | Call the helper, then unlock. |
| 97–100 | `for tx in recipients { let _ = tx.send(message.clone()); }` | Send outside the lock. `tx.send` returns `Result`; `let _ =` discards it (don't crash if one peer is gone). `message.clone()` clones the string bytes per recipient. | Loop over slice, `ch <- msg`; ignoring send errors isn't idiomatic Go but the channel is one-way here. |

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

### 4f. Lines 103–111 — `Hub::send_event`

```rust
    fn send_event(&self, tx: &ClientSender, event: &str) {
        let message = json!({
            "type": event
        })
        .to_string();

        let _ = tx.send(message);
    }
```

| Line | Code | What it means | Go comparison |
|---|---|---|---|
| 104 | `tx: &ClientSender` | Borrow the sender; don't take ownership. | `tx chan<- string` |
| 105–107 | `json!({ "type": event }).to_string()` | Build JSON via the `json!` macro, then stringify. | `json.Marshal(map[string]any{"type": event})` then `string(...)` |
| 110 | `let _ = tx.send(message);` | Send; ignore result with `let _ =`. | `tx <- msg` (ignoring a closed-channel panic isn't possible in Go; here we just don't check) |

`tx.send(message)` **moves** `message` into the channel; `send_event`
can't use `message` afterward — exactly like sending a slice-backed value
where the receiver takes over the backing array.

---

## 5. Lines 113–116 — `ConnectParams`

```rust
#[derive(Deserialize)]
struct ConnectParams {
    room: String,
}
```

| Line | Code | What it means | Go comparison |
|---|---|---|---|
| 113 | `#[derive(Deserialize)]` | Attribute: ask the compiler to generate `Deserialize` impl for this struct. | Go struct tags: `` `json:"room"` `` + `json.Unmarshal` at runtime. Rust does it at compile time via code generation (procedural macro). |
| 114–116 | `struct ConnectParams { room: String }` | Struct with one owned `String` field. | `type ConnectParams struct { Room string `json:"room"` }` |

Serde's `Deserialize` reads the `?room=...` query string and fills the
struct automatically.

---

## 6. Lines 118–130 — `websocket_handler`

```rust
async fn websocket_handler(
    ws: WebSocketUpgrade,
    Query(params): Query<ConnectParams>,
    State(hub): State<Arc<Hub>>,
) -> Response {
    let room = params.room;

    if room.is_empty() || room.len() > 64 {
        return (
            StatusCode::BAD_REQUEST,
            "Invalid room",
        ).into_response();
    }

    ws.on_upgrade(move |socket| handle_socket(socket, hub, room))
}
```

| Line | Code | What it means | Go comparison |
|---|---|---|---|
| 118 | `async fn websocket_handler(...)` | Async function; returns a future that the Tokio runtime polls. | `http.Handler` — but the body can `.await` without blocking a thread. |
| 119 | `ws: WebSocketUpgrade` | Axum extractor: pulls the WebSocket upgrade request from the HTTP request. | Part of `http.Request` handling; axum extracts it for you. |
| 120 | `Query(params): Query<ConnectParams>` | Extractor: parse `?room=...` into `ConnectParams`, bind to `params`. Destructuring in function arguments. | `room := r.URL.Query().Get("room")` plus manual validation. |
| 121 | `State(hub): State<Arc<Hub>>` | Extractor: pull shared app state (an `Arc<Hub>`) bound to `hub`. | Passing a shared pointer through closure or context; axum injects it via `State`. |
| 122 | `) -> Response {` | Returns an axum `Response`. | `http.Handler` writes to `ResponseWriter`; here you return the response value. |
| 123 | `let room = params.room;` | Move the `String` out of the struct. | `room := params.Room` (Go strings copy the header, not bytes) |
| 125 | `if room.is_empty() \|\| room.len() > 64 {` | `len()` counts bytes (same as Go for ASCII). Reject empty or too-long room names. | `if room == "" \|\| len(room) > 64` |
| 126–128 | `return (StatusCode::BAD_REQUEST, "Invalid room").into_response();` | Tuple implements `IntoResponse`; converts to HTTP 400. | `http.Error(w, "Invalid room", http.StatusBadRequest)` |
| 129 | `ws.on_upgrade(move |socket| handle_socket(socket, hub, room))` | Register the upgrade callback. `move` captures `hub` and `room` by value (moves them into the closure). | `go func() { ... }(hub, room)` — `move` is like explicitly listing captured variables so they're owned by the closure/thread. |
| 130 | `handle_socket(socket, hub, room)` | Spawns the per-connection logic. | Starting a handler goroutine. |

**`move` closures**: By default Rust closures borrow captured variables.
`move` forces ownership transfer into the closure — necessary here because
the closure may outlive the calling function (it runs when the WebSocket
actually upgrades). Go goroutines capture by reference implicitly; Rust
makes the capture mode explicit.

---

## 7. Lines 136–241 — `handle_socket`

This is the heart of the file. It registers the client, sends lifecycle
events, then runs one `loop { tokio::select! { ... } }` that fuses the
reader and writer into a single task (Go would use two goroutines plus a
select).

### Setup (lines 136–158)

```rust
async fn handle_socket(socket: WebSocket, hub: Arc<Hub>, room: String) {
    let id = hub.next_id();

    // Each client gets an outgoing message queue.
    let (tx, mut rx): (ClientSender, _) = mpsc::unbounded_channel::<String>();

    // Register the client.
    let count = hub.add(&room, id, tx.clone());

    println!(
        "Client {} joined room '{}' ({} peers)",
        id, room, count
    );

    // Notify this client.
    hub.send_event(&tx, "joined");

    // Notify existing clients.
    if count > 1 {
        hub.broadcast(&room, id, json!({"type": "peer-joined"}).to_string());

        hub.send_event(&tx, "peer-present");
    }

    // Split WebSocket into independent reader/writer halves.
    let (mut sender, mut receiver) = socket.split();
```

| Line | Code | What it means | Go comparison |
|---|---|---|---|
| 136–137 | `async fn handle_socket(socket: WebSocket, hub: Arc<Hub>, room: String)` | Takes ownership of `socket`, `hub` (clone of the `Arc`), `room`. | A handler func; `Arc<Hub>` is like passing `*Hub` but with ref counting. |
| 138 | `let id = hub.next_id();` | Allocate unique `ClientId`. | Atomic counter increment. |
| 140 | `let (tx, mut rx): (ClientSender, _) = ...` | Create channel: `tx` sends, `rx` receives. `tx` is `ClientSender`. `mut` because we'll call `.recv()` which mutates the receiver. | `tx := make(chan string); rx := tx` — same channel split into send/receive halves. `mut` needed because receiving advances internal state. |
| 143 | `let count = hub.add(&room, id, tx.clone());` | Register; clone `tx` so the hub keeps a sender while we keep `tx` too. | Passing the channel to the hub; both sides hold a reference. |
| 145 | `println!(...)` | Macro with format string. Note: `println!` can panic on write error; fine for a demo server. | `fmt.Printf` / `log.Printf` |
| 148 | `hub.send_event(&tx, "joined");` | Send `{"type": "joined"}` to ourselves. | Writing to our own channel. |
| 151–155 | `if count > 1 { broadcast peer-joined; send_event peer-present; }` | Tell others a new peer arrived; tell ourselves someone else is here. | Same fan-out as the Go server in 02. |
| 158 | `let (mut sender, mut receiver) = socket.split();` | Split the WebSocket into independent send/receive halves so we can use them in `select!`. | In Go you'd read and write the same `conn` from two goroutines. |

### The select loop (lines 161–232)

```rust
    // Process incoming and outgoing messages concurrently.
    loop {
        tokio::select! {

            // Messages arriving from the browser.
            incoming = receiver.next() => {
                match incoming {

                    Some(Ok(Message::Text(text))) => {
                        let data = text.to_string();

                        match serde_json::from_str::<serde_json::Value>(&data) {
                            Ok(value) => {
                                match value["type"].as_str() {
                                    Some("offer")
                                    | Some("answer")
                                    | Some("candidate") => {
                                        hub.broadcast(
                                            &room,
                                            id,
                                            data,
                                        );
                                    }

                                    other => {
                                        println!(
                                            "Client {} sent unsupported message: {:?}",
                                            id, other
                                        );
                                    }
                                }
                            }

                            Err(error) => {
                                println!(
                                    "Invalid JSON from client {}: {}",
                                    id, error
                                );
                            }
                        }
                    }

                    Some(Ok(Message::Close(_))) | None => {
                        break;
                    }

                    Some(Ok(_)) => {
                        // Ignore binary, ping and pong messages.
                    }

                    Some(Err(error)) => {
                        println!(
                            "WebSocket error for client {}: {}",
                            id, error
                        );
                        break;
                    }
                }
            }

            // Messages queued for this browser.
            outgoing = rx.recv() => {
                match outgoing {
                    Some(data) => {
                        if sender.send(Message::Text(data.into())).await.is_err() {
                            break;
                        }
                    }

                    None => break,
                }
            }
        }
    }
```

| Line(s) | Code | What it means | Go comparison |
|---|---|---|---|
| 162 | `loop {` | Infinite loop. | `for {` |
| 163 | `tokio::select! { ... }` | Wait on multiple async channels; whichever completes first runs its branch. | `select { case ... }` — but async-aware; branches are async blocks. |
| 166 | `incoming = receiver.next() => { ... }` | Branch A: wait for a message from the browser. `receiver.next()` yields `Option<Result<Message, Error>>`. | `case msg, err := <-conn.ReadMessage()` — but note `receiver` here is the *split WebSocket receive half*. |
| 167 | `match incoming {` | Pattern-match on `Option<Result<...>>`. Exhaustive: every arm must be covered. | `switch msg, err := ...; { ... }` but exhaustive and expression-based. |
| 169 | `Some(Ok(Message::Text(text))) => {` | Arm for a successful text frame. `text` binds the payload. | `case msg, err := ...; if err == nil || msg.Type == TextMessage` |
| 170 | `let data = text.to_string();` | Convert the axum `Message` text to an owned `String`. | `data := string(msg.Payload)` |
| 172 | `match serde_json::from_str::<serde_json::Value>(&data) {` | Parse JSON into a dynamic `Value`; turbofish `<serde_json::Value>` tells serde which type to produce. | `var value any; json.Unmarshal([]byte(data), &value)` |
| 174–177 | `match value["type"].as_str() { ... }` | Index into the JSON object (returns `Value`), try to read as string. Match on `Some("offer") | Some("answer") | Some("candidate")` (or-patterns) vs `other =>` catch-all. | Type-assert + switch on string; Go needs manual `if v, ok := value["type"].(string); ok { switch v { ... } }`. Rust's `match` is exhaustive: `other` covers all remaining strings. |
| 178–182 | `hub.broadcast(&room, id, data);` | Relay the raw JSON text to other peers. `data` moves into `broadcast`. | `h.broadcast(room, id, data)` |
| 184–189 | `other => { ... }` | Catch-all for unsupported message types: log and keep running. | `default:` with logging |
| 191–196 | `Err(error) => { println!(...) }` | JSON parse error: log and keep running. | `if err != nil { log.Printf(...); continue }` |
| 198–200 | `Some(Ok(Message::Close(_))) | None => { break; }` | Or-pattern: close frame OR stream ended → exit loop. | `case err == io.EOF` / close frame handling |
| 202–204 | `Some(Ok(_)) => { /* ignore binary, ping, pong */ }` | Catch-all for other message types. | `default:` |
| 206–212 | `Some Err(error) => { ... break; }` | WebSocket transport error: log and exit. | Error handling on read |
| 215 | `outgoing = rx.recv() => { ... }` | Branch B: wait for a message queued for this browser. `rx.recv()` yields `Option<String>`; `None` means all senders dropped (channel closed). | `case data := <-tx:` where `tx` is the channel to this browser |
| 217–220 | `if sender.send(Message::Text(data.into())).await.is_err() { break; }` | Wrap as text frame, `.await` the async send, break if socket closed. `data.into()` converts `String` → `Message::Text`. | `conn.WriteMessage(TextMessage, []byte(data))` with error check |
| 222 | `None => break,` | Channel closed → exit. | `case <-ctx.Done()` / channel closed |

**`select!` vs goroutines**: Go would spawn two goroutines (reader loop,
writer loop) sharing the connection. Rust fuses them into one `select!`
task because `mpsc` + socket split make that safe and avoids cross-task
synchronization. The downside: `select!` can drop the *other* branch's
future when one completes (cancellation safety), which is fine here because
we `break` out of the outer `loop` anyway, restarting `select!` fresh.

### Cleanup (lines 235–241)

```rust
    // Clean up when the connection ends.
    hub.remove(&room, id);

    hub.broadcast(&room, id, json!({"type": "peer-left"}).to_string());

    println!(
        "Client {} left room '{}'",
        id, room
    );
```

| Line(s) | Code | What it means | Go comparison |
|---|---|---|---|
| 236 | `hub.remove(&room, id);` | Deregister; drop empty room. | `delete(h.rooms[room], id)` |
| 238 | `hub.broadcast(... "peer-left" ...)` | Tell remaining peers we're gone. | Same fan-out |
| 240–241 | `println!(...)` | Log departure. | `log.Printf` |

---

## 8. Lines 290–310 — `main`

```rust
#[tokio::main]
async fn main() {
    let hub = Arc::new(Hub::new());

    let app = Router::new()
        .route("/ws", get(websocket_handler))
        .fallback_service(get(static_handler))
        .with_state(hub);

    let listener = tokio::net::TcpListener::bind(
        "0.0.0.0:8080"
    )
    .await
    .unwrap();

    println!("Rust signaling server listening on :8080");

    axum::serve(listener, app)
        .await
        .unwrap();
}
```

| Line(s) | Code | What it means | Go comparison |
|---|---|---|---|
| 290 | `#[tokio::main]` | Attribute macro: sets up the Tokio async runtime and runs `async fn main` on it. | Go has a built-in runtime; Rust needs an explicit one (`tokio`). |
| 291 | `async fn main() {` | Async entry point. | `func main()` — but body can `.await`. |
| 292 | `let hub = Arc::new(Hub::new());` | Wrap `Hub` in an atomically reference-counted pointer so multiple tasks can share it. | `hub := &Hub{}` (shared pointer implicit); Rust makes sharing explicit via `Arc`. |
| 294–297 | `Router::new().route(...).fallback_service(...).with_state(hub)` | Build the axum router: `/ws` → handler, everything else → serve embedded assets via `static_handler`, attach `hub` as state. | `mux := http.NewServeMux(); mux.HandleFunc("/ws", ...); mux.Handle("/", http.FileServer(...))` |
| 295 | `.route("/ws", get(websocket_handler))` | Route GET `/ws` to the handler. | `mux.HandleFunc("/ws", handler)` |
| 296 | `.fallback_service(get(static_handler))` | Serve files compiled into the binary via `include_dir` for unmatched routes. Runs from any directory (assets embedded at compile time). | `http.FileServer(http.Dir("static"))` |
| 297 | `.with_state(hub)` | Make `hub` available to extractors as `State<Arc<Hub>>`. | Closing over `hub` in handlers; axum passes it via request state. |
| 299–303 | `TcpListener::bind("0.0.0.0:8080").await.unwrap()` | Bind to port 8080 on all interfaces. `.await` the async bind; `unwrap()` panics on failure. | `net.Listen("tcp", ":8080")` + `if err != nil` |
| 305 | `println!(...)` | Startup log. | `log.Printf` |
| 307–309 | `axum::serve(listener, app).await.unwrap()` | Serve forever. | `http.Serve(listener, mux)` |

**`unwrap()`**: Rust's `unwrap()` panics if the `Result` is `Err`. Go's
equivalent is `log.Fatalf` on error. This file uses `unwrap()` at startup
points where failure should stop the server; in production you'd propagate
errors with `?` or match on `Err`.

---

## 9. Ownership map: one message end to end

Trace a chat message from Peer A's browser to Peer B's browser:

| Step | Code | What happens to ownership |
|---|---|---|
| Browser A sends JSON text | `receiver.next()` → `Some(Ok(Message::Text(text)))` | `text` is an owned `String` moved out of the `Message` enum. |
| Peer B parse | `serde_json::from_str::<Value>(&data)` | Borrows `data`; produces an owned `Value`. |
| Relay decision | `hub.broadcast(&room, id, data)` | `data` (the `String`) **moves** into `broadcast`. `add`/`broadcast` take `&self` (borrow) but `message: String` by value. |
| Inside `broadcast` | `tx.send(message.clone())` per recipient | `message.clone()` duplicates the string bytes so each recipient gets an independent copy; the last recipient still consumes the clone. |
| Queued | channel stores `String` | The `mpsc` channel owns each queued `String` until received. |
| Peer B's writer | `rx.recv()` → `Some(data)`; `sender.send(Message::Text(data.into())).await` | `data` moves out of the channel; `.into()` converts `String` → `Message::Text`; sent over the socket. |
| Browser B receives | — | WebSocket frame delivered. |

Contrast with Go: a Go `chan string` holds a string header (pointer + len); both sender and receiver share the backing bytes. Rust moves the `String` (heap allocation + len/capacity) so only one owner exists at any time; `.clone()` is required explicitly when you want multiple owners.

---

## 10. Error handling in this file

| Situation | Code | What happens | Go analog |
|---|---|---|---|
| Mutex lock poisoned | `.lock().unwrap()` | Panics (process dies). | `sync.Mutex` never fails to lock; no equivalent. |
| JSON parse fails | `Err(error) => { println!(...) }` | Logged; connection stays open. | `if err != nil { log.Printf(...); continue }` |
| WebSocket send fails | `.await.is_err() { break; }` | Exit the loop; cleanup runs. | `if err := conn.WriteMessage(...); err != nil { break }` |
| Port already in use | `.bind(...).await.unwrap()` | Panic; server exits. | `if err := net.Listen(...); err != nil { log.Fatal(err) }` |
| Channel send fails | `let _ = tx.send(...)` | Silently ignored (`_` discards the `Result`). | No direct equivalent; Go channels don't report send failures to the sender except panics on closed channels. |

`let _ =` means "I know this might fail and I don't care." In Go you'd
write `_ = ...` or simply not check. Note this is a demo; production code
would propagate errors with `?` or handle them explicitly.

---

## 11. Quick syntax reference

| Syntax | Where | Meaning | Go analog |
|---|---|---|---|
| `let x = v` | everywhere | Bind immutable variable `x` to `v`. | `x := v` but immutable. |
| `let mut x = v` | lines 53, 64, 78 | Bind mutable variable (the lock guard). | `x := v` (Go vars are mutable). |
| `&T` | `&self`, `&str` | Borrow a reference (read-only, shared). | Pointer / string. |
| `&mut T` | `rooms.get_mut` | Borrow mutably (exclusive access). | Pointer you can write through. |
| `move \|args\| body` | line 133 | Closure that takes ownership of captures. | Goroutine capturing by value explicitly. |
| `match v { ... }` | lines 167, 174, 216 | Exhaustive pattern match on an enum/value. | `switch` with mandatory `default`. |
| `Some(x) \|\| None` | line 198 | Or-pattern: match either case. | No direct equivalent; two `case`s. |
| `Option<T>` | `get(room)`, `recv()` | Value may be absent: `Some(T)` or `None`. | Pointer that may be `nil`, or `bool, ok` idiom. |
| `Result<T, E>` | `lock()`, `send()` | Success or error: `Ok(T)` or `Err(E)`. | `(T, error)` return. |
| `.unwrap()` | lines 53, 64, 78, 303, 307 | Extract value from `Option`/`Result`, panic if `None`/`Err`. | `log.Fatal` on error, or direct use assuming non-nil. |
| `let _ =` | lines 94, 110 | Discard a `Result` intentionally. | Ignoring an error return. |
| `#[attr]` | lines 113, 294 | Attribute: metadata / code generation. | No equivalent; closest is `//go:generate` (different purpose). |
| `.await` | lines 228, 303, 307 | Suspend until async operation completes. | Blocking channel op / I/O (but non-blocking to the runtime). |
| `impl T` | line 40 | Implement methods for type `T`. | Methods on `*T`. |
| `Self` | lines 42–45 | Alias for the type in `impl`. | The type itself. |
| `::<Vec<_>>` | line 87 | Turbofish: explicit type argument for generic function. | No equivalent; Go infers generics at call site since 1.18 but never needs this syntax. |
| `enum` | `Message::Text(...)`, `Ok`/`Err`, `Some`/`None` | Sum type: one of several variants. | Interface + type switch, but exhaustive at compile time. |
| `mod` / `use super::*` | line 311 | `mod tests` defines a submodule; `use super::*` imports every item from the parent module, including private ones (`STATIC_DIR`, `static_handler`). | `package tests` in a separate `_test.go` file; unexported names accessible because same package. |
| `#[cfg(test)]` | line 310 | Compiles the module only under `cargo test`; excluded from normal builds. | `*_test.go` files only build during `go test`. |
| `#[test]` / `#[tokio::test]` | lines 318, 344 | Marks a test function. Plain `#[test]` runs sync; `#[tokio::test]` spins up a Tokio runtime so async bodies may `.await`. | `func TestXxx(t *testing.T)` — discovered by name prefix. |
| `assert!` / `assert_eq!` | lines 321, 334 | Macros that panic (caught per-test by the harness) if the condition / equality fails. | `if !cond { t.Fatal(...) }` / `if got != want { t.Errorf(...) }`. |
| `.expect(msg)` | line 318 | Extracts `Some`/`Ok` and panics with `msg` on `None`/`Err`. | `if f == nil { t.Fatal("...") }`. |
| `.parse::<T>()` | line 344 | Parses a string into type `T` via the `FromStr` trait; `::<T>` is turbofish explicit type annotation. | `url.Parse(...)`. |
| `use http_body_util::BodyExt as _` | line 433 | Imports only the trait so its methods (`.collect()`) are in scope, without binding a name; `_` discards the import name. | No equivalent; Go trait-like behavior needs an interface type. |

---
---

## 12. Embedded static assets & tests

The server embeds `static/` at compile time (`static STATIC_DIR: Dir = include_dir!("static")` around lines 247–249) and serves it through `static_handler` (lines 263–284). After `main`, a `#[cfg(test)]` module (lines 310–477) verifies both the embedding and the handler end to end — all **13 tests pass** under `cargo test`.

### 12a. Code under test

| Item | Lines | What it does | Go comparison |
|---|---|---|---|
| `static STATIC_DIR: Dir = include_dir!("static")` | 247–249 | Embeds the entire `static/` tree into the binary at compile time. `STATIC_DIR` is a static global you can query with `.get_file(path)`. | `//go:embed static` plus an `embed.FS` you query with `ReadFile`. |
| `content_type(path)` | 251–261 | Extension → MIME string (`text/html`, `application/javascript`, …), defaulting to `application/octet-stream`. | `mime.TypeByExtension(filepath.Ext(path))`. |
| `static_handler(uri)` | 263–284 | Async axum request handler: strips the leading `/`, maps `/` → `index.html`, looks up the file in `STATIC_DIR`, and returns a 200 with the right content type or a 404. | `http.FileServer(http.Dir("static"))` plus an `index.html` fallback you'd write yourself. |

`main` wires it in with `.fallback_service(get(static_handler))` (line 296) — unmatched routes (everything except `/ws`) fall through to this handler.

### 12b. Test module scaffolding

| Lines | Code | What it means | Go comparison |
|---|---|---|---|
| 310 | `#[cfg(test)]` | Attribute gating: compile this module only under `cargo test`. Normal `cargo build` excludes it entirely. | `*_test.go` files only build during `go test`. |
| 311 | `mod tests { ... }` | Defines a submodule named `tests` inside the binary crate. | A separate test package (`package tests_test`), but here it's inline in the same file. |
| 312 | `use super::*;` | Imports every item from the parent module — including **private** ones (`STATIC_DIR`, `static_handler`, `content_type`, `Hub`, `ClientId`, `ClientSender`, …). Tests live in the same logical package, so privacy doesn't block them. | Same-package `*_test.go` accessing unexported names. |
| 318 | `#[test]` | Attribute marking a synchronous test function. | `func TestXxx(t *testing.T)` — Rust tests are found by attribute, not by `Test` name prefix. |
| 344 | `#[tokio::test]` | Attribute marking an **async** test; the attribute spins up a Tokio runtime so the body may `.await`. | No direct equivalent; async tests need an executor. |

### 12c. Test walkthrough (in file order)

| Test | Lines | What it checks | Go equivalent |
|---|---|---|---|
| `embedded_static_contains_index_html` | 319–327 | `STATIC_DIR.get_file("index.html")` returns `Some`, the contents are non-empty and contain `<!DOCTYPE html>`. | `f, err := fs.ReadFile("static/index.html"); err == nil && len(f) > 0 && strings.Contains(string(f), "<!DOCTYPE html>")`. |
| `embedded_static_contains_app_js` | 329–335 | `STATIC_DIR.get_file("app.js")` returns `Some` with non-empty contents. | `fs.ReadFile("static/app.js")` succeeds and is non-empty. |
| `content_type_matches_extension` | 337–376 | Four `assert_eq!` cases: `.html`, `.js`, `.css`, and unknown extension → `application/octet-stream`. | Table-driven `if got != want { t.Errorf(...) }`. |
| `static_handler_serves_index_html_for_root` | 341–353 | `GET /` → 200, `Content-Type: text/html; charset=utf-8`, body starts with `<!DOCTYPE html>`. | `httptest.NewRecorder` + handler, check `Code == 200`, `Header().Get("Content-Type")`, body contains `<!DOCTYPE html>`. |
| `static_handler_serves_app_js` | 355–364 | `GET /app.js` → 200, `Content-Type: application/javascript`, non-empty body. | Same recorder pattern, expect JavaScript MIME type. |
| `static_handler_returns_404_for_missing` | 366–371 | `GET /does-not-exist.txt` → 404. | Same recorder pattern, expect `Code == 404`. |
| `next_id_starts_at_one_and_increments` | 378–385 | `Hub::new()` hands out `ClientId` values `1`, then `2`. | Atomic counter increment. |
| `add_returns_number_of_clients_in_room` | 387–394 | First client added to a room reports `1` peer; a second reports `2`. | `len(h.rooms[room])` after insert. |
| `broadcast_skips_sender_and_other_rooms` | 396–414 | A broadcast in `room-a` from client A reaches client B in the same room, but not sender A nor client C in `room-b`. | Fan-out with sender filter. |
| `broadcast_reaches_all_other_clients_in_room` | 416–434 | A broadcast in `room-a` from client A reaches both B and C in the same room; sender A gets nothing. | Fan-out to every other member. |
| `broadcast_to_room_with_no_clients_is_noop` | 436–446 | Broadcasting to an empty room panics nowhere and delivers to no one. | No-op fan-out. |
| `remove_last_client_deletes_empty_room` | 448–458 | Removing the only client deletes the room key from the `Rooms` map. | `delete(h.rooms, room)` when empty. |
| `send_event_sends_type_only_json` | 460–466 | `send_event(&tx, "joined")` delivers `{"type":"joined"}` — no `data` field. | Writing `{"type":"joined"}` to the client's channel. |

**Details worth noting:**

- `get_file` returns `Option<&File>` — `.expect("index.html should be embedded")` unwraps and panics with a message if `None`. In Go you'd write `if err != nil { t.Fatal(...) }` instead.
- `contents()` gives `&[u8]`; `String::from_utf8_lossy` converts to a lossy UTF-8 string (`string(b)` in Go).
- `resp.headers()[header::CONTENT_TYPE]` indexes the header map by the `CONTENT_TYPE` constant and compares to the expected string literal — Go's `resp.Header().Get("Content-Type")` does the same thing with less ceremony.
- The async tests (`static_handler_*`) need `#[tokio::test]` because `static_handler` is `async` and its result must be `.await`ed.
- `body_to_string` (lines 468–476) reads the axum response body: `use http_body_util::BodyExt as _` imports the `BodyExt` trait so `.collect()` is in scope without binding a name (`_` discards the import name); `into_body().collect().await` drains the stream (`io.ReadAll` in Go); `to_bytes()` gives the bytes; `from_utf8_lossy` converts to string.
- `assert_eq!` uses `Debug` formatting on failure, so you see both values — like `t.Errorf("got %v, want %v", got, want)`.
- The seven `Hub` tests (lines 378–466) exercise the refactored type aliases (`ClientId`, `ClientSender`, `RoomClients`, `Rooms`) — they were written first (TDD red step) and confirm the aliases behave identically to the old nested generics. Two of them (`broadcast_reaches_all_other_clients_in_room`, `broadcast_to_room_with_no_clients_is_noop`) are characterization tests for the `recipients`/`broadcast` refactor.

### 12d. Running the tests

From `03-signaling-rust/`:

```bash
cargo test
cargo test --release
```

Output: `test result: ok. 13 passed; 0 failed`. The test module compiles to its own test binary under `target/debug/deps/`, run once and then discarded — nothing is left in the repo but source (per the build-artifact rule, `target/` is ignored).

---

## How this maps to `02-signaling-go`

If you've read chapter 02, the differences are:

| | `02-signaling-go` | `03-signaling-rust` |
|---|---|---|
| Language | Go | Rust 2024 |
| Web framework | `coder/websocket` (raw WS) | `axum 0.8` (WS + HTTP router) |
| Async | goroutines + `select` | Tokio runtime + `async`/`.await` + `select!` |
| Shared state | `sync.Mutex` + map | `Arc<Mutex<Rooms>>` where `Rooms = HashMap<String, RoomClients>` (type aliases `ClientId`, `ClientSender`, `RoomClients`, `Rooms` in `src/main.rs`) |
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
4. What does `move` on line 133 capture, and why?
   <details><summary>Answer</summary>`hub` and `room` are moved into the closure because the closure runs later (when the WebSocket upgrades), potentially after `websocket_handler` returns.</details>
5. Translate `Hub::add` into Go in one function signature.
   <details><summary>Answer</summary>`func (h *Hub) add(room string, id uint64, tx chan<- string) int` — plus a `sync.Mutex` around the maps, locked inside. In Rust the alias is `fn add(&self, room: &str, id: ClientId, tx: ClientSender) -> usize`.</details>
6. Why does `broadcast` clone `message` per recipient?
   <details><summary>Answer</summary>`String` moves on send; cloning gives each recipient an independent copy so ownership isn't consumed by the first `tx.send`.</details>
7. What replaces Go's `select { case ... }` here?
   <details><summary>Answer</summary>`tokio::select! { ... }` around `receiver.next()` (from browser) and `rx.recv()` (to browser).</details>
8. Where would a real app replace `.unwrap()`?
   <details><summary>Answer</summary>At startup (bind, serve) you'd return a `Result` from `main` or match on `Err`; in the hot path (JSON parse, WS send) you already handle errors explicitly instead of unwrapping.</details>
9. Why can the test module call `STATIC_DIR` and `static_handler` directly without importing them from another crate?
   <details><summary>Answer</summary>`use super::*` pulls every item from the parent module into scope, including private ones — tests live in the same logical package, just like a same-package `*_test.go` file in Go can access unexported names.</details>
10. When do you need `#[tokio::test]` instead of `#[test]`?
   <details><summary>Answer</summary>When the test body `.await`s an async function. `#[tokio::test]` spins up a Tokio runtime; plain `#[test]` runs a synchronous function with no async context.</details>