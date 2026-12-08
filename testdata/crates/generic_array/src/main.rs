use generic_array::typenum::{U3, U4};
use generic_array::functional::FunctionalSequence;
use generic_array::sequence::GenericSequence;
use generic_array::{arr, GenericArray};

fn main() {
    let a: GenericArray<u32, U3> = GenericArray::clone_from_slice(&[1, 2, 3]);
    let b = a.map(|x| x * 10);
    println!("{:?} {:?} {}", a, b, a.len());
    let c: GenericArray<u8, U4> = arr![u8; 4, 3, 2, 1];
    println!("{:?} sum={}", c.as_slice(), c.iter().map(|&x| x as u32).sum::<u32>());
    let z = GenericArray::<i16, U4>::default();
    println!("{:?}", z);
    let g = GenericArray::<usize, U4>::generate(|i| i * i);
    println!("{:?}", g);
}
