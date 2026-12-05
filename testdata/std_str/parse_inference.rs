use std::num::ParseIntError;
use std::str::FromStr;

#[derive(Debug, PartialEq)]
struct Point {
    x: i32,
    y: i32,
}

#[derive(Debug)]
enum PointError {
    Format,
    Num(ParseIntError),
}

impl From<ParseIntError> for PointError {
    fn from(e: ParseIntError) -> Self {
        PointError::Num(e)
    }
}

impl FromStr for Point {
    type Err = PointError;
    fn from_str(s: &str) -> Result<Self, Self::Err> {
        let (a, b) = s.trim_matches(|c| c == '(' || c == ')').split_once(',').ok_or(PointError::Format)?;
        Ok(Point { x: a.trim().parse()?, y: b.trim().parse()? })
    }
}

fn parse_sum(s: &str) -> Result<u8, ParseIntError> {
    let mut total = 0u8;
    for part in s.split('+') {
        let n: u8 = part.trim().parse()?;
        total = total.checked_add(n).unwrap_or(u8::MAX);
    }
    Ok(total)
}

fn parse_it(s: &str) -> Result<i64, String> {
    let v: i64 = s.parse().map_err(|e: ParseIntError| format!("{}: {}", s, e))?;
    Ok(v * 2)
}

fn tail(s: &str) -> Result<u16, ParseIntError> {
    s.parse()
}

fn generic<T: FromStr>(s: &str) -> Option<T> {
    s.parse().ok()
}

fn main() {
    println!("{:?}", "(1, 2)".parse::<Point>());
    println!("{:?}", Point::from_str("3,-4"));
    match "(1, x)".parse::<Point>() {
        Ok(p) => println!("{:?}", p),
        Err(e) => println!("{:?}", e),
    }
    match "12".parse::<Point>() {
        Ok(p) => println!("{:?}", p),
        Err(e) => println!("{:?}", e),
    }
    let p: Point = "(7,8)".parse().unwrap();
    println!("{}", p == Point { x: 7, y: 8 });
    println!("{:?} {:?} {:?}", parse_sum("1+2+3"), parse_sum("200+100"), parse_sum("1+x"));
    println!("{:?} {:?}", parse_sum("256"), parse_sum(""));
    println!("{:?} {:?}", parse_it("21"), parse_it("2x"));
    println!("{:?} {:?}", tail("65535"), tail("65536"));
    println!("{:?} {:?}", tail("-1"), tail(" 7"));
    println!("{:?} {:?}", generic::<u8>("255"), generic::<u8>("256"));
    println!("{:?} {:?}", generic::<f32>("2.5"), generic::<char>("x"));
    println!("{:?}", generic::<bool>("true"));

    let a: u8 = "255".parse().unwrap_or(0);
    let b: u8 = "256".parse().unwrap_or(0);
    let c: i8 = "-129".parse().unwrap_or(i8::MIN);
    let d: u32 = "-1".parse().unwrap_or(7);
    println!("{} {} {} {}", a, b, c, d);
    let e: Option<u8> = "300".parse().ok();
    let f: Option<u8> = "30".parse().ok();
    println!("{:?} {:?}", e, f);
    let g: Result<u8, _> = "300".parse();
    println!("{:?}", g.is_err());
    let h = "300".parse::<u8>().is_err();
    println!("{}", h);
    let nums: Vec<u8> = "1 2 3".split(' ').map(|x| x.parse().unwrap()).collect();
    println!("{:?}", nums);
    let sum: u32 = "10 20 30".split(' ').map(|x| x.parse::<u32>().unwrap()).sum();
    println!("{}", sum);
    let m: f64 = "1e3".parse().unwrap();
    let n: f32 = "0.1".parse().unwrap();
    println!("{} {}", m, n);
    let mut total = 0.0f64;
    for t in ["1.5", "2.25", "-0.75"] {
        total += t.parse::<f64>().unwrap();
    }
    println!("{}", total);
    let words: Vec<u64> = "18446744073709551615 0".split_whitespace().filter_map(|w| w.parse().ok()).collect();
    println!("{:?}", words);
    let big: i128 = "-170141183460469231731687303715884105728".parse().unwrap();
    println!("{}", big);
    let t: (i32, f64) = ("5".parse().unwrap(), "2.5".parse().unwrap());
    println!("{:?}", t);
    let arr: [u8; 3] = ["1", "2", "3"].map(|s| s.parse().unwrap());
    println!("{:?}", arr);
    let strs: Vec<String> = vec![1, 2, 3].iter().map(|n: &i32| n.to_string()).collect();
    println!("{:?}", strs);
    let lens: Vec<usize> = ["a", "bb", "ccc"].iter().map(|s| s.len()).collect();
    println!("{:?}", lens);
    let up: Vec<String> = ["a", "b"].iter().map(|s| s.to_uppercase()).collect();
    println!("{:?}", up);
    let owned: Vec<String> = ["x", "y"].iter().map(|s| s.to_string()).collect();
    println!("{:?}", owned);
    let from: Vec<String> = ["p", "q"].into_iter().map(String::from).collect();
    println!("{:?}", from);
    let trimmed: Vec<&str> = [" a ", "b "].iter().map(|s| s.trim()).collect();
    println!("{:?}", trimmed);
    let trimmed2: Vec<&str> = [" a ", "b "].into_iter().map(str::trim).collect();
    println!("{:?}", trimmed2);
    let l2: Vec<usize> = ["a", "bb"].into_iter().map(str::len).collect();
    println!("{:?}", l2);
    let abs: Vec<i32> = vec![-1, 2, -3].into_iter().map(i32::abs).collect();
    println!("{:?}", abs);
    let roots: Vec<f64> = vec![4.0, 9.0].into_iter().map(f64::sqrt).collect();
    println!("{:?}", roots);
    let mx = [3, 9, 4].iter().copied().fold(i32::MIN, i32::max);
    println!("{}", mx);
    let digits: u32 = "a1b2c3".chars().filter_map(|c| c.to_digit(10)).sum();
    println!("{}", digits);
    let chars: String = "hello".chars().map(|c| c.to_ascii_uppercase()).collect();
    println!("{}", chars);
    let ok: Vec<char> = "abc".chars().filter(char::is_ascii_alphabetic).collect();
    println!("{:?}", ok);
}
