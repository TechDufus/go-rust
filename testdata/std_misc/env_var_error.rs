// env::var fails with std::env::VarError::NotPresent, matched and printed
// (libc build.rs env_flag).
use std::env::{self, VarError};

fn env_flag(key: &str) -> bool {
    match env::var(key) {
        Ok(x) if x == "0" => false,
        Err(VarError::NotPresent) => false,
        Err(VarError::NotUnicode(_)) => panic!("non-unicode var for `{key}`"),
        Ok(_) => true,
    }
}

fn main() {
    println!("{} {}", env_flag("GORUST_SURELY_UNSET_VAR"), env_flag("HOME"));
    match env::var("GORUST_SURELY_UNSET_VAR") {
        Err(e) => println!("{} {:?}", e, e),
        Ok(v) => println!("{}", v),
    }
    println!("{:?}", env::var("GORUST_SURELY_UNSET_VAR").is_err());
}
