use typenum::{Integer, Prod, Sum, Unsigned, N3, P5, U12, U3, U4};

fn main() {
    println!("{}", <Prod<U3, U4> as Unsigned>::USIZE);
    println!("{}", <Sum<U12, U3> as Unsigned>::U32);
    println!("{}", <Sum<N3, P5> as Integer>::I32);
    println!("{}", U12::to_u64());
}
