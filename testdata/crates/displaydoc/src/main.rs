use displaydoc::Display;

#[derive(Display, Debug)]
enum MyError {
    /// invalid header (expected {expected}, found {found})
    InvalidHeader { expected: String, found: String },
    /// missing attribute `{0}`
    MissingAttr(String),
    /// unknown error
    Unknown,
}

fn main() {
    let e1 = MyError::InvalidHeader { expected: "a".into(), found: "b".into() };
    let e2 = MyError::MissingAttr("foo".into());
    let e3 = MyError::Unknown;
    println!("e1={}", e1);
    println!("e2={}", e2);
    println!("e3={}", e3);
}
