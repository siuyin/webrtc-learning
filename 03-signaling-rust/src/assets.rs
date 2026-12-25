use axum::{
    body::Body,
    http::{StatusCode, Uri, header},
    response::{IntoResponse, Response},
};
use include_dir::{Dir, include_dir};

// The `static/` directory is compiled into the binary so the server runs
// from any working directory (like `//go:embed static` in chapter 02).
pub static STATIC_DIR: Dir = include_dir!("static");

pub fn content_type(path: &str) -> &'static str {
    if path.ends_with(".html") {
        "text/html; charset=utf-8"
    } else if path.ends_with(".js") {
        "application/javascript"
    } else if path.ends_with(".css") {
        "text/css; charset=utf-8"
    } else {
        "application/octet-stream"
    }
}

pub async fn static_handler(uri: Uri) -> Response {
    let path = uri.path();
    let path = path.strip_prefix('/').unwrap_or(path);

    // Resolve the actual file to serve: directory-style requests fall back
    // to `index.html` (mirrors `ServeDir` default behavior).
    let resolved_path = if path.is_empty() || path.ends_with('/') {
        format!("{path}index.html")
    } else {
        path.to_string()
    };

    let file = STATIC_DIR.get_file(&resolved_path);

    match file {
        Some(file) => Response::builder()
            .header(header::CONTENT_TYPE, content_type(&resolved_path))
            .body(Body::from(file.contents().to_vec()))
            .unwrap(),
        None => (StatusCode::NOT_FOUND, "not found").into_response(),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use http_body_util::BodyExt as _;

    async fn body_to_string(resp: Response) -> String {
        let collected = resp
            .into_body()
            .collect()
            .await
            .expect("reading response body should not fail");
        String::from_utf8_lossy(&collected.to_bytes()).to_string()
    }

    #[test]
    fn embedded_static_contains_index_html() {
        let file = STATIC_DIR
            .get_file("index.html")
            .expect("index.html should be embedded");
        assert!(!file.contents().is_empty());
        let content = String::from_utf8_lossy(file.contents());
        assert!(content.contains("<!DOCTYPE html>"));
    }

    #[test]
    fn embedded_static_contains_app_js() {
        let file = STATIC_DIR
            .get_file("app.js")
            .expect("app.js should be embedded");
        assert!(!file.contents().is_empty());
    }

    #[test]
    fn content_type_matches_extension() {
        assert_eq!(content_type("index.html"), "text/html; charset=utf-8");
        assert_eq!(content_type("app.js"), "application/javascript");
        assert_eq!(content_type("style.css"), "text/css; charset=utf-8");
        assert_eq!(content_type("unknown.bin"), "application/octet-stream");
    }

    #[tokio::test]
    async fn static_handler_serves_index_html_for_root() {
        let uri: Uri = "/".parse().unwrap();
        let resp = static_handler(uri).await;
        assert_eq!(resp.status(), StatusCode::OK);
        assert_eq!(
            resp.headers()[header::CONTENT_TYPE],
            "text/html; charset=utf-8"
        );
        let body = body_to_string(resp).await;
        assert!(body.contains("<!DOCTYPE html>"));
    }

    #[tokio::test]
    async fn static_handler_serves_app_js() {
        let uri: Uri = "/app.js".parse().unwrap();
        let resp = static_handler(uri).await;
        assert_eq!(resp.status(), StatusCode::OK);
        assert_eq!(
            resp.headers()[header::CONTENT_TYPE],
            "application/javascript"
        );
        let body = body_to_string(resp).await;
        assert!(!body.is_empty());
    }

    #[tokio::test]
    async fn static_handler_returns_404_for_missing() {
        let uri: Uri = "/does-not-exist.txt".parse().unwrap();
        let resp = static_handler(uri).await;
        assert_eq!(resp.status(), StatusCode::NOT_FOUND);
    }
}
