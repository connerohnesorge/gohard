-- The initial value is no event, and a driver that drives it again makes
-- none.
--
-- std: 2008
-- ghdl-differs: S'last_value is the default of the signal, not of its source
-- nvc-differs: S'delayed starts with '0', not with the value of S

entity e is
  port (y : out integer := 5; z : out bit := '1');
end;

architecture x of e is
begin
  y <= 5;
  z <= '1';
end;

entity attributes_tb is
end;

architecture sim of attributes_tb is
  signal y : integer := 1;
  signal z : bit;
begin
  u : entity work.e port map (y, z);
  process (y, z) begin
    report to_string(y) & to_string(z) & " ev " &
      to_string(y'event) & " last " & to_string(y'last_value) &
      to_string(z'last_value) &
      to_string(z'stable) & to_string(z'delayed(0 ns));
  end process;
  process begin
    wait until z = '1' for 3 ns;
    report "woke at " & to_string(now);
    wait;
  end process;
end;
