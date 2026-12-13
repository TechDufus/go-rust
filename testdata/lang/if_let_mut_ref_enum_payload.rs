// `if let Pat::Ident(i) = &mut p { i.f = None }` writes p's payload, not a
// copy (tokio-macros' clean_pattern on syn::Pat).
#[derive(Debug)]
struct PatIdent {
    by_ref: Option<u8>,
    mutability: Option<u8>,
    name: String,
}

#[derive(Debug)]
enum Pat {
    Ident(PatIdent),
    Wild,
}

fn clean(pat: &mut Pat) {
    match pat {
        Pat::Ident(ident) => {
            ident.by_ref = None;
            ident.mutability = None;
        }
        Pat::Wild => {}
    }
}

fn main() {
    let mut p = Pat::Ident(PatIdent { by_ref: Some(1), mutability: Some(2), name: "v".into() });
    if let Pat::Ident(ident) = &mut p {
        ident.by_ref = None;
    }
    println!("{:?}", p);
    let mut q = Pat::Ident(PatIdent { by_ref: Some(1), mutability: Some(2), name: "w".into() });
    clean(&mut q);
    println!("{:?}", q);
    let mut r: Pat = Pat::Ident(PatIdent { by_ref: Some(1), mutability: Some(2), name: "x".into() });
    if let Pat::Ident(ident) = &mut r {
        ident.mutability = None;
        ident.name.push('!');
    }
    println!("{:?} {:?}", r, Pat::Wild);
}
