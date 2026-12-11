use winnow::ascii::{alpha1, dec_int, digit1, multispace0, multispace1};
use winnow::combinator::{alt, delimited, opt, preceded, separated, separated_pair, terminated};
use winnow::prelude::*;
use winnow::token::take_while;

#[derive(Debug, PartialEq, Clone)]
enum Expr {
    Num(i64),
    Add(Box<Expr>, Box<Expr>),
    Sub(Box<Expr>, Box<Expr>),
    Mul(Box<Expr>, Box<Expr>),
}

fn ws<'a, O>(p: impl Parser<&'a str, O, winnow::error::ContextError>) -> impl Parser<&'a str, O, winnow::error::ContextError> {
    delimited(multispace0, p, multispace0)
}

fn atom(s: &mut &str) -> winnow::Result<Expr> {
    alt((ws(dec_int).map(Expr::Num), delimited(ws('('), expr, ws(')')))).parse_next(s)
}

fn term(s: &mut &str) -> winnow::Result<Expr> {
    let init = atom.parse_next(s)?;
    winnow::combinator::repeat(0.., preceded(ws('*'), atom))
        .fold(move || init.clone(), |acc, r| Expr::Mul(Box::new(acc), Box::new(r)))
        .parse_next(s)
}

fn expr(s: &mut &str) -> winnow::Result<Expr> {
    let init = term.parse_next(s)?;
    winnow::combinator::repeat(0.., (ws(alt(('+', '-'))), term))
        .fold(move || init.clone(), |acc, (op, r)| {
            if op == '+' { Expr::Add(Box::new(acc), Box::new(r)) } else { Expr::Sub(Box::new(acc), Box::new(r)) }
        })
        .parse_next(s)
}

fn eval(e: &Expr) -> i64 {
    match e {
        Expr::Num(n) => *n,
        Expr::Add(a, b) => eval(a) + eval(b),
        Expr::Sub(a, b) => eval(a) - eval(b),
        Expr::Mul(a, b) => eval(a) * eval(b),
    }
}

fn list(s: &mut &str) -> winnow::Result<Vec<u32>> {
    delimited('[', separated(0.., digit1.parse_to::<u32>(), (',', multispace0)), ']').parse_next(s)
}

fn kv<'a>(s: &mut &'a str) -> winnow::Result<(&'a str, &'a str)> {
    separated_pair(alpha1, ws('='), take_while(1.., |c: char| c.is_alphanumeric() || c == '.')).parse_next(s)
}

fn main() {
    for src in ["1 + 2 * 3", "(1 + 2) * 3", "10 - 4 - 3", "2 * (3 + 4) * 5 - -6", "1 +", "abc"] {
        match expr.parse(src) {
            Ok(e) => println!("{} = {}", src, eval(&e)),
            Err(e) => println!("{} -> error at {}", src, e.offset()),
        }
    }
    println!("{:?}", list.parse("[1, 2,3,  40]"));
    println!("{:?}", list.parse("[]"));
    println!("{}", list.parse("[1,,2]").is_err());
    let mut input = "name = value.1 rest";
    println!("{:?} left={:?}", kv.parse_next(&mut input), input);
    let mut input = "   \t\n tail";
    println!("{:?} {:?}", multispace1::<_, winnow::error::ContextError>.parse_next(&mut input), input);
    let mut input = "-42abc";
    println!("{:?} {:?}", dec_int::<_, i32, winnow::error::ContextError>.parse_next(&mut input), input);
    let mut input = "xyz";
    println!("{:?}", opt::<_, _, winnow::error::ContextError, _>(digit1).parse_next(&mut input));
    let mut input = "abc;";
    println!("{:?}", terminated(alpha1::<_, winnow::error::ContextError>, ';').parse_next(&mut input));
    println!("{:?}", "0x1F".strip_prefix("0x").map(|h| winnow::ascii::hex_uint::<_, u32, winnow::error::ContextError>.parse(h)));
    println!("{:?}", winnow::token::literal::<_, _, winnow::error::ContextError>("ab").parse_peek("abcd"));
}
