use serde::{Deserialize, Serialize};
use std::collections::BTreeMap;

#[derive(Debug, Deserialize, Serialize)]
struct Config {
    name: String,
    version: u32,
    debug: bool,
    tags: Vec<String>,
    server: Server,
    #[serde(default)]
    extra: BTreeMap<String, i64>,
}

#[derive(Debug, Deserialize, Serialize)]
struct Server {
    host: String,
    port: u16,
}

fn main() {
    let src = r#"
name = "probe"
version = 3
debug = true
tags = ["a", "b"]

[server]
host = "localhost"
port = 8080

[extra]
x = 1
y = -2
"#;
    let c: Config = toml::from_str(src).unwrap();
    println!("{:?}", c);
    print!("{}", toml::to_string(&c).unwrap());
    let v: toml::Value = toml::from_str("a = [1, 2]\nb = { c = 'd' }").unwrap();
    println!("{} {}", v["a"][1], v["b"]["c"]);
    let e = toml::from_str::<Config>("name = 1").unwrap_err();
    println!("{}", e.message());
}
