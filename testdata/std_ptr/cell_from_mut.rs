use std::cell::Cell;

fn main() {
    let mut x = 10i32;
    let cx = Cell::from_mut(&mut x);
    cx.set(42);
    println!("{}", x);

    let slice: &mut [i32] = &mut [1, 2, 3];
    let cell_slice: &Cell<[i32]> = Cell::from_mut(slice);
    let slice_cell: &[Cell<i32>] = cell_slice.as_slice_of_cells();
    slice_cell[1].set(20);
    println!("{} {:?}", slice_cell.len(), slice);

    let mut array: [i32; 3] = [1, 2, 3];
    let cell_array: &Cell<[i32; 3]> = Cell::from_mut(&mut array);
    let array_cell: &[Cell<i32>; 3] = cell_array.as_array_of_cells();
    array_cell[0].set(99);
    array_cell[2].update(|v| v + 7);
    println!("{:?}", array);
}
