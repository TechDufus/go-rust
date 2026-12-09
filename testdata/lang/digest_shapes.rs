// Shapes the digest / sha2 crates rely on: collecting mapped Strings into a
// String, `p as *const _` taking its pointee from the parameter or from a
// `&*` target, a `self: Box<Self>` trait-object method (the box moves into
// the call, dropped once), and `x.output_size()` resolving to the `&self`
// method when another trait declares an associated fn of the same name.
#[derive(Clone, Copy, Debug)]
#[repr(C)]
struct Pair {
    a: u32,
    b: u32,
}

unsafe fn read_pair(p: *const Pair) -> Pair {
    p.read_unaligned()
}

unsafe fn load(xs: &mut [Pair; 2], data: *const Pair) {
    xs[0] = read_pair(data.add(1) as *const _);
    xs[1] = read_pair(data as *const _);
}

fn as_words(ps: &[Pair; 2]) -> &[u32; 4] {
    unsafe { &*(ps as *const [Pair; 2] as *const _) }
}

static WORDS: [u32; 4] = [1, 2, 3, 4];

fn hex(data: &[u8]) -> String {
    data.iter().map(|b| format!("{:02x}", b)).collect()
}

struct N(&'static str, Vec<u8>);
impl Drop for N {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

trait Fin {
    fn update(&mut self, d: &[u8]);
    fn finalize(self: Box<Self>) -> Box<[u8]>;
    fn output_size(&self) -> usize;
}

trait Fixed {
    fn output_size() -> usize;
}

impl Fixed for N {
    fn output_size() -> usize {
        32
    }
}

impl Fin for N {
    fn update(&mut self, d: &[u8]) {
        self.1.extend_from_slice(d);
    }
    fn finalize(self: Box<Self>) -> Box<[u8]> {
        println!("finalize {}", self.0);
        self.1.clone().into_boxed_slice()
    }
    fn output_size(&self) -> usize {
        self.1.len()
    }
}

fn main() {
    println!("{}", hex(&[1, 0xab, 255]));
    let words: String = ["ab", "c"].iter().map(|w| w.to_uppercase()).collect();
    println!("{}", words);

    let bytes: [u32; 4] = [10, 20, 30, 40];
    let mut xs = [Pair { a: 0, b: 0 }; 2];
    unsafe {
        load(&mut xs, bytes.as_ptr() as *const _);
        println!("{:?}", xs);
        let p = read_pair(&WORDS[2] as *const u32 as *const _);
        let q = read_pair(WORDS.as_ptr().add(0) as *const u32 as *const _);
        println!("{:?} {:?}", p, q);
    }
    println!("{:?}", as_words(&xs));

    let n = N("s", vec![1]);
    println!("{} {}", n.output_size(), <N as Fixed>::output_size());
    drop(n);

    let mut d: Box<dyn Fin> = Box::new(N("a", vec![]));
    d.update(b"xy");
    d.update(b"z");
    println!("{}", d.output_size());
    let out = d.finalize();
    println!("{:?}", out);
    println!("end");
}
