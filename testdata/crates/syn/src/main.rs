fn main() {
    let f: syn::ItemFn = syn::parse_str("fn add(a: u8, b: u8) -> u8 { a + b }").unwrap();
    println!("{} {}", f.sig.ident, f.sig.inputs.len());
    let s: syn::ItemStruct = syn::parse_str("struct P<T> { x: T, y: Vec<T> }").unwrap();
    let names: Vec<String> = s.fields.iter().map(|f| f.ident.as_ref().unwrap().to_string()).collect();
    println!("{} {:?} {}", s.ident, names, s.generics.params.len());
    let e: syn::Expr = syn::parse_str("1 + 2 * x").unwrap();
    match e {
        syn::Expr::Binary(b) => println!("binary {}", matches!(b.op, syn::BinOp::Add(_))),
        _ => println!("other"),
    }
    println!("{}", syn::parse_str::<syn::Type>("&'a mut [u8]").is_ok());
    println!("{}", syn::parse_str::<syn::Expr>("1 +").is_err());
}
