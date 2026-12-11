use quote::quote;
use synstructure::{AddBounds, Structure};

fn show(src: &str) {
    let input: syn::DeriveInput = syn::parse_str(src).unwrap();
    let s = Structure::new(&input);
    println!("variants={} ", s.variants().len());
    for v in s.variants() {
        let name = v.ast().ident.to_string();
        let names: Vec<String> = v
            .bindings()
            .iter()
            .map(|b| format!("{}:{}", b.binding, b.ast().ident.as_ref().map(|i| i.to_string()).unwrap_or("_".into())))
            .collect();
        println!("  {} {:?}", name, names);
    }
    let body = s.each(|bi| quote!(drop(#bi)));
    println!("{}", body);
    let sum = s.fold(quote!(0usize), |acc, bi| quote!(#acc + ::core::mem::size_of_val(#bi)));
    println!("{}", sum);
}

fn main() {
    show("struct P { x: u32, y: String }");
    show("struct T(u8, u16);");
    show("enum E { A, B(u8), C { v: Vec<i32>, w: bool } }");

    let input: syn::DeriveInput = syn::parse_str("struct W<T: Clone, U> { a: T, b: U, c: usize }").unwrap();
    let mut s = Structure::new(&input);
    s.add_bounds(AddBounds::Fields);
    let imp = s.bound_impl(quote!(::mymod::Tr), quote!(fn f(&self) -> usize { 3 }));
    println!("{}", imp);
    let mut filtered = Structure::new(&input);
    filtered.filter(|bi| bi.ast().ident.as_ref().map(|i| i != "c").unwrap_or(true));
    println!("{}", filtered.each(|bi| quote!(#bi.clone())));
    let q: syn::DeriveInput = syn::parse_str("enum Q { A(u8), B }").unwrap();
    let mut m = Structure::new(&q);
    m.filter_variants(|v| v.ast().ident == "A");
    println!("{}", m.variants().len());
    println!("{}", m.each(|bi| quote!(*#bi)));
}
