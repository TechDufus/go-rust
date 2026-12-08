use block_buffer::generic_array::typenum::U4;
use block_buffer::{BlockBuffer, Eager, Lazy};

fn main() {
    let mut buf = BlockBuffer::<U4, Eager>::default();
    let mut blocks: Vec<Vec<u8>> = Vec::new();
    buf.digest_blocks(b"abcdefghij", |bs| {
        for b in bs {
            blocks.push(b.to_vec());
        }
    });
    println!("{:?} pos={} rem={}", blocks, buf.get_pos(), buf.remaining());
    let tail = buf.pad_with_zeros();
    println!("{:?}", tail.to_vec());
    let mut lazy = BlockBuffer::<U4, Lazy>::default();
    let mut n = 0;
    lazy.digest_blocks(b"abcdefgh", |bs| n += bs.len());
    println!("lazy blocks={} pos={}", n, lazy.get_pos());
}
