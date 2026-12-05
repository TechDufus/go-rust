//~ E0658
trait Tr {
    const K: u32;
}

fn eq<T: Tr<K = 3>>() {}

fn boxed(_f: Box<dyn Fn<(u8,), Output = u8>>) {}

fn sugar(_f: Box<dyn Fn(u8) -> u8>) {}

fn asyncb(_f: impl async Fn()) {}

fn main() {
    let _ = for<'a> |x: &'a u8| -> &'a u8 { x };
}
