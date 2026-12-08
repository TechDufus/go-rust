use memchr::{memchr, memchr2, memchr3, memrchr, memmem};

fn main() {
    let hay = b"the quick brown fox jumps over the lazy dog; the quick brown fox!";
    println!("memchr={:?}", memchr(b'q', hay));
    println!("memrchr={:?}", memrchr(b'q', hay));
    println!("memchr2={:?}", memchr2(b'z', b'j', hay));
    println!("memchr3={:?}", memchr3(b';', b'!', b'z', hay));
    println!("find={:?}", memmem::find(hay, b"brown fox"));
    println!("rfind={:?}", memmem::rfind(hay, b"brown fox"));
    let all: Vec<usize> = memmem::find_iter(hay, b"the").collect();
    println!("all={:?}", all);
    let bytes: Vec<usize> = memchr::memchr_iter(b'o', hay).collect();
    println!("o_pos={:?}", bytes);
}
