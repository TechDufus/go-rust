use std::fmt;
use std::num::ParseIntError;

#[derive(Debug)]
enum AppError {
    Parse(ParseIntError),
    Negative(i64),
}

impl fmt::Display for AppError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            AppError::Parse(e) => write!(f, "parse error: {}", e),
            AppError::Negative(n) => write!(f, "negative: {}", n),
        }
    }
}

impl From<ParseIntError> for AppError {
    fn from(e: ParseIntError) -> Self {
        AppError::Parse(e)
    }
}

fn parse_positive(s: &str) -> Result<i64, AppError> {
    let n: i64 = s.trim().parse()?;
    if n < 0 {
        return Err(AppError::Negative(n));
    }
    Ok(n)
}

fn sum_all(items: &[&str]) -> Result<i64, AppError> {
    let mut total = 0;
    for it in items {
        total += parse_positive(it)?;
    }
    Ok(total)
}

fn first_char_upper(s: &str) -> Option<char> {
    let c = s.chars().next()?;
    Some(c.to_ascii_uppercase())
}

fn divide(a: f64, b: f64) -> Result<f64, String> {
    if b == 0.0 {
        Err("division by zero".to_string())
    } else {
        Ok(a / b)
    }
}

fn main() {
    println!("{:?}", parse_positive("42"));
    match parse_positive("-7") {
        Ok(v) => println!("ok {}", v),
        Err(e) => println!("error: {}", e),
    }
    match parse_positive("abc") {
        Ok(v) => println!("ok {}", v),
        Err(e) => println!("error: {}", e),
    }
    println!("{:?}", sum_all(&["1", "2", "3"]).unwrap());
    println!("{}", sum_all(&["1", "x"]).is_err());
    println!("{:?} {:?}", first_char_upper("rust"), first_char_upper(""));
    println!("{:?}", divide(1.0, 4.0));
    println!("{:?}", divide(1.0, 0.0));
    let r: Result<u8, _> = "300".parse::<u8>();
    println!("{:?}", r);
    let v: Result<Vec<i32>, _> = "1,2,3".split(',').map(|s| s.parse::<i32>()).collect();
    println!("{:?}", v);
    let bad: Result<Vec<i32>, _> = "1,b,3".split(',').map(|s| s.parse::<i32>()).collect();
    println!("{}", bad.is_err());
    let o: Option<Vec<i32>> = vec![Some(1), Some(2)].into_iter().collect();
    println!("{:?}", o);
    let x = divide(10.0, 2.0).map(|v| v * 2.0).unwrap_or(0.0);
    println!("{}", x);
    let e = divide(1.0, 0.0).unwrap_or_else(|msg| { println!("handled {}", msg); -1.0 });
    println!("{}", e);
}
