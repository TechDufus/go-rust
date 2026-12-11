// std::env::set_var / remove_var change what env::var / var_os read back;
// keys and values may be &str or String.
use std::env;

fn main() {
    let key = "GORUST_PARITY_ENV_TEST";
    println!("{:?}", env::var(key).is_err());
    env::set_var(key, "one");
    println!("{:?} {:?}", env::var(key), env::var_os(key).is_some());
    env::set_var(String::from(key), String::from("two") + "!");
    println!("{:?}", env::var(key));
    env::remove_var(key);
    println!("{:?} {:?}", env::var(key).is_err(), env::var_os(key));
}
