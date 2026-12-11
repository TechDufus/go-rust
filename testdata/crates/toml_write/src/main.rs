use toml_write::{ToTomlKey, ToTomlValue, TomlKey, TomlKeyBuilder, TomlString, TomlStringBuilder, TomlWrite as _};

fn sv(x: TomlString<'_>) -> String {
    let mut o = String::new();
    o.value(&x).unwrap();
    o
}

fn kv(x: TomlKey<'_>) -> String {
    let mut o = String::new();
    o.key(&x).unwrap();
    o
}

fn main() {
    let mut out = String::new();
    out.open_table_header().unwrap();
    out.key("server").unwrap();
    out.close_table_header().unwrap();
    out.newline().unwrap();
    for (k, v) in [("host", "localhost"), ("greeting", "hi \"there\"\n"), ("path", "C:\\dir"), ("empty", "")] {
        out.key(k).unwrap();
        out.space().unwrap();
        out.keyval_sep().unwrap();
        out.space().unwrap();
        out.value(v).unwrap();
        out.newline().unwrap();
    }
    out.key("port").unwrap();
    out.space().unwrap();
    out.keyval_sep().unwrap();
    out.space().unwrap();
    out.value(8080).unwrap();
    out.newline().unwrap();
    print!("{}", out);

    println!("{}", 42i64.to_toml_value());
    println!("{}", (-7i8).to_toml_value());
    println!("{}", true.to_toml_value());
    println!("{}", 1.5f64.to_toml_value());
    println!("{}", f64::INFINITY.to_toml_value());
    println!("{}", f64::NAN.to_toml_value());
    println!("{}", (-0.0f64).to_toml_value());
    println!("{}", "plain".to_toml_value());
    println!("{}", "tab\there".to_toml_value());
    println!("{}", String::from("é ü").to_toml_value());

    println!("{}", "bare_key-1".to_toml_key());
    println!("{}", "needs quote".to_toml_key());
    println!("{}", "".to_toml_key());
    println!("{}", "dot.ted".to_toml_key());
    println!("{}", "quo\"te".to_toml_key());

    let s = TomlStringBuilder::new("line1\nline2 'quoted'");
    println!("{}", sv(s.as_default()));
    println!("{}", sv(s.as_basic()));
    println!("{}", sv(s.as_ml_basic()));
    println!("{:?}", s.as_literal().map(sv));
    println!("{:?}", s.as_ml_literal().map(sv));
    let lit = TomlStringBuilder::new("C:\\temp");
    println!("{:?}", lit.as_literal().map(sv));
    let k = TomlKeyBuilder::new("key with space");
    println!("{} {:?}", kv(k.as_default()), k.as_unquoted().map(kv));
    println!("{}", kv(k.as_basic()));
    println!("{:?}", k.as_literal().map(kv));
    let mut arr = String::new();
    arr.open_array().unwrap();
    for i in 0..3 {
        if i > 0 {
            arr.val_sep().unwrap();
            arr.space().unwrap();
        }
        arr.value(i).unwrap();
    }
    arr.close_array().unwrap();
    println!("{}", arr);
    let mut inl = String::new();
    inl.open_inline_table().unwrap();
    inl.space().unwrap();
    inl.key("a").unwrap();
    inl.space().unwrap();
    inl.keyval_sep().unwrap();
    inl.space().unwrap();
    inl.value("x").unwrap();
    inl.space().unwrap();
    inl.close_inline_table().unwrap();
    println!("{}", inl);
    let mut aot = String::new();
    aot.open_array_of_tables_header().unwrap();
    aot.key("bin").unwrap();
    aot.close_array_of_tables_header().unwrap();
    println!("{}", aot);
}
