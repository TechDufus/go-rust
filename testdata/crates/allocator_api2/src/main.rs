use allocator_api2::alloc::{Allocator, Global, Layout};
use allocator_api2::boxed::Box;
use allocator_api2::vec::Vec;

fn main() {
    let mut v: Vec<u32, Global> = Vec::new_in(Global);
    for i in 0..10 {
        v.push(i * i);
    }
    println!("{:?} len={} sum={}", v, v.len(), v.iter().sum::<u32>());
    v.retain(|x| x % 2 == 0);
    println!("{:?}", v);

    let b: Box<[i32; 3], Global> = Box::new_in([1, 2, 3], Global);
    println!("{:?} {}", b, b.len());
    let s = Box::new_in(String::from("boxed"), Global);
    println!("{}", s);

    let layout = Layout::new::<u64>();
    println!("size={} align={}", layout.size(), layout.align());
    let ptr = Global.allocate(layout).unwrap();
    println!("allocated_len={}", ptr.len());
    unsafe { Global.deallocate(ptr.cast(), layout) };
    let zero = Global.allocate_zeroed(Layout::array::<u8>(8).unwrap()).unwrap();
    let bytes = unsafe { core::slice::from_raw_parts(zero.as_ptr() as *const u8, 8) };
    println!("{:?}", bytes);
    unsafe { Global.deallocate(zero.cast(), Layout::array::<u8>(8).unwrap()) };
    let big = Layout::from_size_align(1 << 20, 4096).unwrap();
    println!("{} {}", big.size(), big.align());
}
