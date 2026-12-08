use thiserror::Error;

#[derive(Error, Debug)]
enum AppError {
    #[error("io failed on {path}: {code}")]
    Io { path: String, code: i32 },
    #[error("missing key `{0}`")]
    Missing(String),
    #[error("unknown error")]
    Unknown,
}

fn main() {
    let e1 = AppError::Io { path: "/tmp/x".into(), code: 42 };
    let e2 = AppError::Missing("token".into());
    let e3 = AppError::Unknown;
    println!("e1={}", e1);
    println!("e2={}", e2);
    println!("e3={}", e3);
}
