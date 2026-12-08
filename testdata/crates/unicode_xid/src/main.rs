use unicode_xid::UnicodeXID;

fn main() {
    for c in ['a', '_', '1', 'é', '\u{3042}', '-'] {
        println!("{:?} {} {}", c, c.is_xid_start(), c.is_xid_continue());
    }
    println!("{:?}", unicode_xid::UNICODE_VERSION);
}
