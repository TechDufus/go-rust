// A union generic over a const parameter (zerovec's NichedOptionULE<U, N>):
// `Name::<T, 4> { .. }` literals, field reads, and unions reinterpreted from
// raw bytes keep N, so the `[u8; N]` view has its real size.
#[repr(transparent)]
#[derive(Copy, Clone, PartialEq, Debug)]
struct Tiny([u8; 4]);

impl Tiny {
    fn as_str(&self) -> &str {
        let n = self.0.iter().position(|&b| b == 0).unwrap_or(4);
        std::str::from_utf8(&self.0[..n]).unwrap()
    }
}

trait NicheBytes<const N: usize> {
    const NICHE_BIT_PATTERN: [u8; N];
}

impl NicheBytes<4> for Tiny {
    const NICHE_BIT_PATTERN: [u8; 4] = [255; 4];
}

#[repr(C)]
union NichedOptionULE<U: NicheBytes<N> + Copy, const N: usize> {
    niche: [u8; N],
    valid: U,
}

impl<U: NicheBytes<N> + Copy, const N: usize> NichedOptionULE<U, N> {
    fn as_ref(&self) -> Option<&U> {
        unsafe {
            if self.niche == <U as NicheBytes<N>>::NICHE_BIT_PATTERN {
                None
            } else {
                Some(&self.valid)
            }
        }
    }
}

static BYTES: [u8; 12] = [b'L', b'a', b't', b'n', 255, 255, 255, 255, b'H', b'a', b'n', b'i'];

fn get(i: usize) -> Option<&'static str> {
    let ules: &[NichedOptionULE<Tiny, 4>] = unsafe { std::slice::from_raw_parts(BYTES.as_ptr() as *const NichedOptionULE<Tiny, 4>, BYTES.len() / 4) };
    ules.get(i).and_then(|no| no.as_ref()).map(|s| s.as_str())
}

fn main() {
    println!("{:?} {:?} {:?} {:?}", get(0), get(1), get(2), get(3));
    let a = NichedOptionULE::<Tiny, 4> { valid: Tiny(*b"Zyyy") };
    let b = NichedOptionULE::<Tiny, 4> { niche: [255; 4] };
    println!("{:?} {:?}", a.as_ref().map(|t| t.as_str()), b.as_ref());
}
