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

    // A TokenStream interpolated many times (serde_derive's `__Field::` and
    // struct path) must stay intact: each use clones, none steals it.
    let this_value = quote!(__Field);
    let idents: Vec<_> = (0..4u32).map(|i| format_ident!("__field{}", i)).collect();
    let idx: Vec<u64> = (0..4).collect();
    let arms = quote!(#(#idx => Ok(#this_value::#idents)),*);
    println!("{}", arms);
    println!("{}", this_value);
    let struct_path = quote!(Point);
    let names = vec![format_ident!("x"), format_ident!("y")];
    let a = quote!(Ok(#struct_path { #(#names: #names),* }));
    let b = quote!(Ok(#struct_path { #(#names: #names),* }));
    println!("{}\n{}", a, b);
}
