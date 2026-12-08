use crypto_common::typenum::{Unsigned, U16, U32};
use crypto_common::{BlockSizeUser, KeySizeUser, OutputSizeUser};

struct Toy;
impl BlockSizeUser for Toy {
    type BlockSize = U16;
}
impl KeySizeUser for Toy {
    type KeySize = U32;
}
impl OutputSizeUser for Toy {
    type OutputSize = U16;
}

fn main() {
    println!("{} {} {}", Toy::block_size(), Toy::key_size(), Toy::output_size());
    println!("{}", <Toy as BlockSizeUser>::BlockSize::USIZE);
    let k = crypto_common::Key::<Toy>::default();
    println!("{}", k.len());
}
