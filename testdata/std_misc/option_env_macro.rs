// option_env! of an undefined variable is None::<&'static str>.
fn main() {
    let v = option_env!("__GORUST_HOPEFULLY_UNDEFINED__");
    println!("{:?} {}", v, v.is_none());
    println!("{}", option_env!("__GORUST_HOPEFULLY_UNDEFINED__").unwrap_or("fallback"));
}
