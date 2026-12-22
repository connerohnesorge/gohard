library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity tb is
end entity;

architecture sim of tb is
  signal clk, we : std_logic := '0';
  signal addr : std_logic_vector(3 downto 0) := "0000";
  signal din, dout : std_logic_vector(7 downto 0) := x"00";
begin
  dut : entity work.ram port map (clk, we, addr, din, dout);

  process
  begin
    for pass in 0 to 2 loop
      for i in 0 to 15 loop
        addr <= std_logic_vector(to_unsigned(i, 4));
        din <= std_logic_vector(to_unsigned(i * 13 + pass, 8));
        if pass < 2 then
          we <= '1';
        else
          we <= '0';
        end if;
        wait for 5 ns;
        clk <= '1';
        wait for 5 ns;
        clk <= '0';
      end loop;
    end loop;
    wait;
  end process;
end architecture;
