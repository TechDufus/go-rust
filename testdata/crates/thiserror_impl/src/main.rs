use std::error::Error as _;
use std::fmt;
use thiserror::Error;

#[derive(Error, Debug)]
#[error("parse failure at {line}:{col}")]
struct Position {
    line: usize,
    col: usize,
}

#[derive(Error, Debug)]
enum DataError {
    #[error("io: {0}")]
    Io(#[from] std::io::Error),
    #[error("bad number {text:?}")]
    BadNumber {
        text: String,
        #[source]
        source: std::num::ParseIntError,
    },
    #[error("positioned")]
    Pos(#[source] Position),
    #[error(transparent)]
    Fmt(#[from] fmt::Error),
    #[error("limit {limit:>5} exceeded by {over:#x}; {}", .limit + .over)]
    Limit { limit: u32, over: u32 },
    #[error("unit variant")]
    Unit,
    #[error("tuple {0} {1:.2}")]
    Tuple(i32, f64),
}

#[derive(Error, Debug)]
#[error("wrapped: {inner}")]
struct Wrapped {
    inner: DataError,
    _marker: Marker,
}

#[derive(Debug, Default)]
struct Marker;

#[derive(Error, Debug)]
#[error("unit struct")]
struct UnitErr;

#[derive(Error, Debug)]
#[error(transparent)]
struct Passthrough(#[from] DataError);

fn parse(s: &str) -> Result<i64, DataError> {
    s.parse::<i64>().map_err(|e| DataError::BadNumber { text: s.to_string(), source: e })
}

fn read() -> Result<(), DataError> {
    let e: std::io::Error = std::io::ErrorKind::NotFound.into();
    Err(e)?
}

fn main() {
    println!("{:?}", parse("12"));
    let e = parse("12x").unwrap_err();
    println!("{}", e);
    println!("{:?}", e.source().map(|s| s.to_string()));
    let e = read().unwrap_err();
    println!("{} | {}", e, matches!(e, DataError::Io(_)));
    println!("{:?}", e.source().is_some());
    println!("{}", DataError::Pos(Position { line: 3, col: 9 }));
    println!("{:?}", DataError::Pos(Position { line: 3, col: 9 }).source().map(|s| s.to_string()));
    println!("{}", DataError::from(fmt::Error));
    println!("{}", DataError::Limit { limit: 10, over: 255 });
    println!("{} / {}", DataError::Unit, DataError::Tuple(-4, 3.14159));
    println!("{}", UnitErr);
    let p = Passthrough::from(DataError::Unit);
    println!("{} {:?}", p, p.source().is_none());
    let w = Wrapped { inner: DataError::Unit, _marker: Marker };
    println!("{}", w);
    let boxed: Box<dyn std::error::Error + Send + Sync> = Box::new(parse("zz").unwrap_err());
    println!("{}", boxed);
    let mut chain = Vec::new();
    let mut cur: Option<&dyn std::error::Error> = Some(&*boxed);
    while let Some(c) = cur {
        chain.push(c.to_string());
        cur = c.source();
    }
    println!("{:?}", chain);
}
