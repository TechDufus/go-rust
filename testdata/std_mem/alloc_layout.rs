use std::alloc::Layout;
fn main() {
    let l = Layout::new::<u64>();
    println!("{:?} {} {}", l, l.size(), l.align());
    println!("{:?}", Layout::for_value(&[1u16, 2, 3][..]));
    println!("{:?}", Layout::from_size_align(7, 3));
    println!("{:?}", Layout::array::<u32>(5).unwrap());
    println!("{}", std::mem::size_of::<Option<Layout>>());
    let b: Box<dyn std::any::Any> = Box::new(5u8);
    println!("{:?}", Layout::for_value(&*b));
}
