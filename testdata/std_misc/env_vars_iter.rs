// std::env::vars / vars_os: every (name, value) pair, a variable set by the
// program included, agreeing with var / var_os.
use std::env;

fn main() {
    env::set_var("GORUST_VARS_PIN", "a=b");
    let found: Vec<(String, String)> = env::vars().filter(|(k, _)| k == "GORUST_VARS_PIN").collect();
    println!("{:?}", found);
    let mut agree = true;
    let mut n = 0;
    for (k, v) in env::vars_os() {
        n += 1;
        if env::var_os(&k).as_deref() != Some(v.as_os_str()) {
            agree = false;
        }
    }
    println!("agree={} nonempty={}", agree, n > 0);
}
