// std parse and conversion errors are real types: Debug, Display, kind(),
// propagation through `?` into a user error, and Rust's parse grammar (no
// trimming, overflow by sign, `+`, float forms, bool and char).
use std::convert::TryFrom;
use std::fmt;
use std::num::{IntErrorKind, ParseFloatError, ParseIntError, TryFromIntError};

#[derive(Debug)]
enum AppError {
    Parse(ParseIntError),
    Neg(i64),
}

impl From<ParseIntError> for AppError {
    fn from(e: ParseIntError) -> Self {
        AppError::Parse(e)
    }
}

impl fmt::Display for AppError {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        match self {
            AppError::Parse(e) => write!(f, "parse: {}", e),
            AppError::Neg(n) => write!(f, "negative: {}", n),
        }
    }
}

fn app(s: &str) -> Result<i64, AppError> {
    let n: i64 = s.trim().parse()?;
    if n < 0 {
        return Err(AppError::Neg(n));
    }
    Ok(n * 2)
}

fn stringly(s: &str) -> Result<f64, String> {
    s.parse::<f64>().map_err(|e| e.to_string())
}

fn main() {
    let e: TryFromIntError = u8::try_from(300i32).unwrap_err();
    println!("{:?} | {}", e, e);
    let e2 = i8::try_from(-200i64).unwrap_err();
    println!("{:?} | {}", e2, e2);
    for s in ["abc", "", "99999999999", "-99999999999", "-", "+", "12", "+12", " 12", "-0"] {
        match s.parse::<i32>() {
            Ok(v) => println!("ok {}", v),
            Err(e) => println!("{:?} | {} | {:?}", e, e, e.kind()),
        }
    }
    for s in ["-1", "256", "255", "1_0"] {
        println!("{:?}", s.parse::<u8>());
    }
    println!("{}", *"".parse::<u64>().unwrap_err().kind() == IntErrorKind::Empty);
    println!("{:?} {:?}", i64::from_str_radix("-ff", 16), u32::from_str_radix("zz", 36));
    for s in ["x1", "", "1.", ".5", "1e3", "1e", "inf", "-NaN", " 1", "0x10", "+2.5E-1"] {
        let f: Result<f64, ParseFloatError> = s.parse();
        match f {
            Ok(v) => println!("ok {}", v),
            Err(e) => println!("{} | {:?}", e, e),
        }
    }
    println!("{:?} {:?}", "true1".parse::<bool>(), "false".parse::<bool>());
    println!("{:?} {:?} {:?}", "ab".parse::<char>(), "".parse::<char>(), "é".parse::<char>());
    let r: Result<u8, _> = 256u16.try_into();
    println!("{:?}", r);
    println!("{:?} {:?}", char::try_from(0xD800u32), char::try_from(0x1F600u32));
    for s in [" 21 ", "x", "-4"] {
        match app(s) {
            Ok(v) => println!("ok {}", v),
            Err(e) => println!("err {} / {:?}", e, e),
        }
    }
    println!("{:?} {:?}", stringly("2.5"), stringly("2.5.1"));
    let e = "q".parse::<i8>().unwrap_err();
    println!("{}", e == "z".parse::<i8>().unwrap_err());
    println!("{:>40}|", e);
    let bad: u16 = "70000".parse().unwrap_or(9);
    println!("{}", bad);
    let v: Vec<Result<i32, _>> = "1 2 x".split(' ').map(|s| s.parse::<i32>()).collect();
    println!("{:?}", v);
    "nope".parse::<i32>().unwrap();
}
