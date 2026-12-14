// `bytes.as_ref()` in `fn new<B: ?Sized + AsRef<[u8]>>(bytes: &B)` (winnow's
// BStr): with B = [u8] / str / [u8; 2] the bound is std's `AsRef<[T]>`, not
// the user's `AsRef<BStr> for [u8]` (which calls back into new), and the
// transmute of the slice gives a reference to the unsized newtype.
#[derive(Debug)]
#[repr(transparent)]
pub struct BStr([u8]);

impl BStr {
    pub fn new<B: ?Sized + AsRef<[u8]>>(bytes: &B) -> &Self {
        Self::from_bytes(bytes.as_ref())
    }

    fn from_bytes(slice: &[u8]) -> &Self {
        unsafe { std::mem::transmute(slice) }
    }

    fn as_bytes(&self) -> &[u8] {
        &self.0
    }
}

impl AsRef<[u8]> for BStr {
    fn as_ref(&self) -> &[u8] {
        self.as_bytes()
    }
}

impl AsRef<BStr> for [u8] {
    fn as_ref(&self) -> &BStr {
        BStr::new(self)
    }
}

impl AsRef<BStr> for str {
    fn as_ref(&self) -> &BStr {
        BStr::new(self)
    }
}

fn main() {
    let b = BStr::new(b"ab");
    println!("{:?}", b.as_bytes());
    let s: &BStr = "xyz".as_ref();
    println!("{:?}", s.as_bytes().len());
    let t: &BStr = b"hi"[..].as_ref();
    println!("{:?}", t.as_bytes());
    println!("{:?}", BStr::new(b).as_bytes());
}
