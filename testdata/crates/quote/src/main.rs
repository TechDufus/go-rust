use quote::{format_ident, quote};

fn main() {
    let name = format_ident!("add_{}", "one");
    let n = 1u8;
    let fields = vec![quote!(a), quote!(b)];
    let t = quote! {
        fn #name(x: u8) -> u8 { x + #n }
        struct S { #(#fields: u32),* }
    };
    println!("{}", t);
}
