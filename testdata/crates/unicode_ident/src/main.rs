fn main() {
    for c in ['a', '_', '1', 'é', '\u{3042}', '-', '\u{200c}'] {
        println!("{:?} {} {}", c, unicode_ident::is_xid_start(c), unicode_ident::is_xid_continue(c));
    }
}
