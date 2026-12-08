use bytes::{Buf, BufMut, Bytes, BytesMut};

fn main() {
    let mut buf = BytesMut::with_capacity(64);
    buf.put(&b"hello "[..]);
    buf.put_slice(b"world");
    buf.put_u32(0x12345678);
    buf.put_u16_le(0xABCD);
    println!("len={}", buf.len());

    let mut frozen: Bytes = buf.freeze();
    let head = frozen.split_to(11);
    println!("head={}", std::str::from_utf8(&head).unwrap());
    println!("u32={:#x}", frozen.get_u32());
    println!("u16_le={:#x}", frozen.get_u16_le());
    println!("remaining={}", frozen.remaining());

    let shared = head.clone();
    let sub = shared.slice(6..11);
    println!("sub={}", std::str::from_utf8(&sub).unwrap());
}
