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
