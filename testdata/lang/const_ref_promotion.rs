// References a const initializer takes to rvalues (`&Table { .. }`, `&[..]`)
// are promoted to statics: a const fn returning a struct that holds an
// associated const `&'static` (icu_properties' SINGLETON) must not point into
// its own frame.
#[derive(Debug)]
struct Table<'a> {
    bytes: &'a [u8],
    words: &'a [u16],
}

trait Prop {
    const SINGLETON: &'static Table<'static>;
}

struct Gc;
impl Prop for Gc {
    const SINGLETON: &'static Table<'static> = &Table { bytes: b"abcdef", words: &[7, 8, 9] };
}

const BAKED: &Table<'static> = &Table { bytes: b"xyz", words: &[1] };

struct Borrowed<T: 'static> {
    map: &'static Table<'static>,
    _t: std::marker::PhantomData<T>,
}

impl<T: Prop> Borrowed<T> {
    const fn new() -> Self {
        Borrowed { map: T::SINGLETON, _t: std::marker::PhantomData }
    }
    fn get(&self, i: usize) -> (u8, u16) {
        (self.map.bytes[i], self.map.words[i % self.map.words.len()])
    }
}

fn baked() -> &'static Table<'static> {
    BAKED
}

fn main() {
    let b = Borrowed::<Gc>::new();
    let mut junk = [0u64; 64];
    for (i, j) in junk.iter_mut().enumerate() {
        *j = i as u64 * 31;
    }
    println!("{:?} {:?} {}", b.get(1), b.get(5), junk[63]);
    let t = baked();
    println!("{:?}", t);
}
