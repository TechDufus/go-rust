use serde::{Deserialize, Serialize};
#[derive(Serialize, Deserialize, Debug, PartialEq)]
#[serde(rename_all = "camelCase")]
struct Config { app_name: String, port: u16, #[serde(default)] tags: Vec<String>, mode: Mode, limit: Option<u32> }
#[derive(Serialize, Deserialize, Debug, PartialEq)]
#[serde(tag = "kind")]
enum Mode { Dev, Prod { replicas: u8 } }
fn main() {
    let raw = r#"{"appName":"svc","port":8080,"mode":{"kind":"Prod","replicas":3},"limit":null}"#;
    let c: Config = serde_json::from_str(raw).unwrap();
    println!("{:?}", c);
    println!("{}", serde_json::to_string_pretty(&c).unwrap());
    let v: serde_json::Value = serde_json::from_str(raw).unwrap();
    println!("{} {}", v["mode"]["replicas"], v.get("missing").is_none());
    println!("{}", serde_json::from_str::<Config>("{\"port\":1}").unwrap_err());
}
