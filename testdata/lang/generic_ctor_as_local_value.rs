// A generic constructor bound to a local with no annotation (`let y = Some;`,
// `let w = Wrap;`): its type arguments come from the later call, as rustc
// infers them, not from the binding.
#[derive(Debug)]
struct Wrap<T>(T, u8);

fn apply(x: fn(u32) -> Option<u32>) -> (Option<u32>, Option<u32>) {
    let y = Some;
    (x(42), y(42))
}

fn main() {
    println!("{:?}", apply(Some));
    let w = Wrap;
    let a = w("s", 1);
    let w2 = Wrap;
    let b = w2(2.5f32, 3);
    println!("{:?} {:?}", a, b);
    let ok = Ok::<u8, String>;
    println!("{:?}", ok(7));
    let v: Vec<Option<char>> = vec!['a', 'b'].into_iter().map(Some).collect();
    println!("{:?}", v);
}
