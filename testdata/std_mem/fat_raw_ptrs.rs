// Fat raw pointers: impls on `*const [T]` / `*const T`, ordering and
// equality by data address then length, and promoted literal borrows.
trait Kind {
    fn kind(self) -> &'static str;
}
impl<T> Kind for *const [T] {
    fn kind(self) -> &'static str {
        "slice ptr"
    }
}
impl Kind for *const u8 {
    fn kind(self) -> &'static str {
        "thin ptr"
    }
}

fn main() {
    let a = [1u8, 2, 3, 4];
    let whole = &a[..] as *const [u8];
    let first = &a[0] as *const u8;
    println!("{} {}", whole.kind(), first.kind());

    let ps: Vec<*const [u8]> = vec![&a[0..0], &a[0..1], &a, &a[1..], &a[1..2]];
    for i in 0..ps.len() {
        let row: Vec<String> = (0..ps.len())
            .map(|j| format!("{}{}", (ps[i] < ps[j]) as u8, (ps[i] == ps[j]) as u8))
            .collect();
        println!("{}", row.join(" "));
    }
    let tail = &a[2..] as *const [u8] as *const u8 as usize;
    let base = &a as *const [u8] as *const u8 as usize;
    println!("{}", tail - base);
    println!(
        "{} {}",
        std::ptr::eq(&7u8 as *const u8, &7u8 as *const u8),
        std::ptr::eq(&7u8 as *const u8, &8u8 as *const u8)
    );
}
