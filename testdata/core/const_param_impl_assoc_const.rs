// An associated const of an impl generic over a const parameter
// (`impl<const N: usize> .. for Tiny<N> { const P: [u8; N] = [255; N]; }`,
// tinystr's NICHE_BIT_PATTERN) takes N from the concrete Self.
trait NicheBytes<const N: usize> {
    const NICHE_BIT_PATTERN: [u8; N];
}

#[derive(Copy, Clone)]
struct Tiny<const N: usize>([u8; N]);

impl<const N: usize> NicheBytes<N> for Tiny<N> {
    const NICHE_BIT_PATTERN: [u8; N] = [255; N];
}

#[derive(Copy, Clone)]
struct Script(Tiny<4>);

impl NicheBytes<4> for Script {
    const NICHE_BIT_PATTERN: [u8; 4] = <Tiny<4>>::NICHE_BIT_PATTERN;
}

fn is_niche<U: NicheBytes<N>, const N: usize>(b: [u8; N]) -> bool {
    b == U::NICHE_BIT_PATTERN
}

fn main() {
    println!("{:?}", <Script as NicheBytes<4>>::NICHE_BIT_PATTERN);
    println!("{:?}", <Tiny<3> as NicheBytes<3>>::NICHE_BIT_PATTERN);
    println!("{} {}", is_niche::<Script, 4>([255; 4]), is_niche::<Script, 4>(*b"Latn"));
    println!("{} {}", is_niche::<Tiny<2>, 2>([255; 2]), is_niche::<Tiny<2>, 2>(*b"La"));
}
