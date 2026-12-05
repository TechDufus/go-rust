use std::env;
use std::io::{self, BufRead};

fn main() {
    let args: Vec<String> = env::args().collect();
    println!("argc = {}", args.len());
    println!("extra = {:?}", env::args().skip(1).collect::<Vec<_>>());
    println!("count = {}", env::args().count());
    println!("{:?}", env::var("GO_RUST_SURELY_UNSET_VARIABLE"));
    match env::var("GO_RUST_SURELY_UNSET_VARIABLE") {
        Ok(v) => println!("set to {}", v),
        Err(e) => println!("error: {}", e),
    }
    println!("{}", env::var("GO_RUST_SURELY_UNSET_VARIABLE").unwrap_or("fallback".to_string()));
    println!("{}", env::var("GO_RUST_SURELY_UNSET_VARIABLE").is_err());
    println!("{:?}", env::var_os("GO_RUST_SURELY_UNSET_VARIABLE").is_none());

    let stdin = io::stdin();
    let mut total = 0usize;
    let mut longest = "".to_string();
    for line in stdin.lock().lines() {
        let line = line.unwrap();
        total += 1;
        if line == "end" {
            break;
        }
        longest = line;
    }
    println!("{} lines, last before end: {:?}", total, longest);
    println!("{}", stdin.lock().lines().count());
    std::process::exit(3);
}
