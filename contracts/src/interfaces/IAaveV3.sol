// SPDX-License-Identifier: MIT
pragma solidity ^0.8.28;

/// @title IPoolAddressesProvider
/// @notice Minimal interface for Aave V3 Pool Addresses Provider
interface IPoolAddressesProvider {
    function getPool() external view returns (address);
}

/// @title IPool
/// @notice Minimal interface for Aave V3 Lending Pool — flash loan methods
interface IPool {
    /// @notice Request a flash loan
    /// @param receiverAddress The address of the contract receiving the funds
    /// @param asset The address of the asset being flash-borrowed
    /// @param amount The amount being flash-borrowed
    /// @param params Variadic packed params to pass to the receiver as extra information
    /// @param referralCode The code used to register the integrator originating the operation
    function flashLoanSimple(
        address receiverAddress,
        address asset,
        uint256 amount,
        bytes calldata params,
        uint16 referralCode
    ) external;
}

/// @title IFlashLoanSimpleReceiver
/// @notice Interface that must be implemented by contracts receiving Aave V3 flash loans
interface IFlashLoanSimpleReceiver {
    /// @notice Executes an operation after receiving the flash-borrowed asset
    /// @param asset The address of the flash-borrowed asset
    /// @param amount The amount of the flash-borrowed asset
    /// @param premium The fee of the flash-borrowed asset
    /// @param initiator The address of the flashloan initiator
    /// @param params The byte-encoded params passed when initiating the flashloan
    /// @return True if the execution of the operation succeeds, false otherwise
    function executeOperation(
        address asset,
        uint256 amount,
        uint256 premium,
        address initiator,
        bytes calldata params
    ) external returns (bool);

    function ADDRESSES_PROVIDER() external view returns (IPoolAddressesProvider);

    function POOL() external view returns (IPool);
}
