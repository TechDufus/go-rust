// Raw pointers that address nothing: one past the end of an allocation,
// an unallocated Vec's buffer, ZSTs moved by byte offsets.
#[repr(align(4))]
struct Foo;

const A: *const () = (&() as *const ()).wrapping_byte_add(2);
const C: *const () = (&Foo as *const _ as *const ()).wrapping_byte_add(2);

fn main() {
    let a = [1u8, 2, 3];
    let end = a.as_ptr().wrapping_add(3);
    let end2 = unsafe { a.as_ptr().add(3) };
    println!("{} {}", end == end2, end > a.as_ptr());
    let s = format!("{:?}", end);
    println!("{}", s.starts_with("0x"));

    let v: Vec<i32> = Vec::new();
    println!("{}", v.as_ptr() as usize);
    let e: &[u64] = &[];
    println!("{}", e.as_ptr() as usize);

    println!("{} {}", A.addr(), C.addr());
    let b = (&Foo as *const Foo as *const ()).wrapping_byte_sub(1);
    println!("{}", b.addr());
}
