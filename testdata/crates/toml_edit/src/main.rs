use toml_edit::{array, table, value, Array, DocumentMut, InlineTable, Item, Table, Value};

const SRC: &str = r#"# top comment
[package]
name = "demo"   # inline comment
version = "0.1.0"
authors = ["a", "b"]

[dependencies]
serde = { version = "1", features = ["derive"] }
rand = "0.8"

[[bin]]
name = "one"

[[bin]]
name = "two"
"#;

fn main() {
    let mut doc: DocumentMut = SRC.parse().unwrap();
    println!("{}", doc["package"]["name"].as_str().unwrap());
    println!("{:?}", doc["package"]["authors"].as_array().unwrap().len());
    println!("{:?}", doc["dependencies"]["serde"]["features"][0].as_str());
    println!("{}", doc.to_string() == SRC);

    doc["package"]["version"] = value("0.2.0");
    doc["package"]["edition"] = value(2021);
    doc["package"]["authors"].as_array_mut().unwrap().push("c");
    doc["dependencies"]["rand"] = value("0.9");
    doc["dependencies"]["log"] = value("0.4");
    doc["dependencies"].as_table_mut().unwrap().remove("serde");
    doc["features"] = table();
    doc["features"]["default"] = value(Array::from_iter(["std", "alloc"]));
    doc["features"]["default"].as_array_mut().unwrap().set_trailing_comma(true);
    let mut inline = InlineTable::new();
    inline.insert("path", "../x".into());
    inline.insert("optional", true.into());
    doc["dependencies"]["x"] = Item::Value(Value::InlineTable(inline));
    doc["bin"].as_array_of_tables_mut().unwrap().push(Table::new());
    doc["bin"][2]["name"] = value("three");
    doc["extra"] = array();
    println!("{}", doc);

    println!("{:?}", doc.get("missing").is_none());
    println!("{}", doc.as_table().len());
    for (k, v) in doc["dependencies"].as_table().unwrap().iter() {
        println!("{} => {} ({})", k, v.to_string().trim(), v.type_name());
    }
    let key = doc["package"].as_table().unwrap().get_key_value("name").unwrap().0;
    println!("{:?} {:?}", key.get(), key.as_repr().map(|r| r.as_raw().as_str()));
    println!("{:?}", doc["package"]["name"].as_value().unwrap().decor().suffix().map(|s| s.as_str()));
    println!("{:?}", "a = = 1".parse::<DocumentMut>().map_err(|e| e.to_string()));
    let r = "x = 1\nx = 2".parse::<DocumentMut>();
    println!("{}", r.is_err());
    let t = "k = [1, 2.5, \"s\", true, 1979-05-27, {a=1}]".parse::<DocumentMut>().unwrap();
    for v in t["k"].as_array().unwrap() {
        println!("{}", v.type_name());
    }
}
