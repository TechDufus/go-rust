use serde_json::{json, Value};

fn main() {
    let inputs = [
        r#"{"name":"go-rust","version":6,"ok":true,"empty":null,"items":[1,2,3],"pi":3.14159,"neg":-42.5,"sci":1.5e-10,"big":1e20,"esc":"a\nb\tc\"d\\e"}"#,
        r#"[0.0, -0.0, 2.5, -2.5, 0.1, 0.2, 0.3, 1.2345678901234567, 5e-324, 1.7976931348623157e308]"#,
        r#"{"i64_min":-9223372036854775808,"i64_max":9223372036854775807,"u64_max":18446744073709551615}"#,
    ];
    for (idx, s) in inputs.iter().enumerate() {
        let v: Value = serde_json::from_str(s).unwrap();
        let compact = serde_json::to_string(&v).unwrap();
        let roundtrip: Value = serde_json::from_str(&compact).unwrap();
        assert_eq!(v, roundtrip);
        println!("case {} compact: {}", idx, compact);
    }

    let v0: Value = serde_json::from_str(inputs[0]).unwrap();
    println!("pretty:\n{}", serde_json::to_string_pretty(&v0).unwrap());
    println!("name={} items[1]={} pi={}", v0["name"], v0["items"][1], v0["pi"]);

    let j = json!({
        "alpha": [1, true, null, "hi\nworld"],
        "beta": { "x": 3.14159, "y": -0.000125, "z": 1234567890123456789i64 }
    });
    println!("json!: {}", serde_json::to_string(&j).unwrap());
    println!("to_vec len: {}", serde_json::to_vec(&j).unwrap().len());

    let floats: [f64; 8] = [0.0, 1.0, 2.5, -3.14159, 0.1, 1e-12, 1e25, 5e-324];
    for f in floats {
        println!("f64: {}", serde_json::to_string(&f).unwrap());
    }

    let err = serde_json::from_str::<Value>("{bad}").is_err();
    println!("err={}", err);
}
