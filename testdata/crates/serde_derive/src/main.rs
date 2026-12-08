use serde::{Deserialize, Serialize};

#[derive(Debug, PartialEq, Serialize, Deserialize)]
struct Point {
    x: i32,
    y: i32,
    label: String,
    tags: Vec<String>,
}

#[derive(Debug, PartialEq, Serialize, Deserialize)]
enum Event {
    Ping,
    Click { x: i32, y: i32 },
    Msg(String),
}

fn main() {
    let p = Point {
        x: 10,
        y: -25,
        label: "origin".to_string(),
        tags: vec!["a".to_string(), "b".to_string()],
    };
    let s = serde_json::to_string(&p).unwrap();
    println!("point={}", s);
    let p2: Point = serde_json::from_str(&s).unwrap();
    println!("eq={}", p == p2);

    let events = vec![
        Event::Ping,
        Event::Click { x: 3, y: 4 },
        Event::Msg("hello".to_string()),
    ];
    let es = serde_json::to_string(&events).unwrap();
    println!("events={}", es);
    let events2: Vec<Event> = serde_json::from_str(&es).unwrap();
    println!("events_eq={}", events == events2);
}
