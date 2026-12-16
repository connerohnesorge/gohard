entity md is
end entity md;

architecture a of md is
  signal s : bit;
begin
  p1 : process
  begin
    s <= '1';
    wait;
  end process p1;

  p2 : process
  begin
    s <= '0';
    wait;
  end process p2;
end architecture a;
