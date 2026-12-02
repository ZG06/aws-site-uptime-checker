import os
import re
import json
import boto3
import subprocess
from jsonschema import validate, exceptions

# Absolute path to this script directory
SCRIPT_ABS_PATH = os.path.dirname(os.path.abspath(__file__))

# Excepted JSON schema of the urls file
JSON_SCHEMA = {
    "type": "array",
    "items": {
        "type": "string",
        "format": "uri"
    }
}

# --- Helper Functions ---

# Parse the json file content and validate it.
def is_valid_json(file):
    print("Validating the JSON file structure...")
    
    try:
        with open(file) as f:
            data = json.loads(f.read())
            validate(data, JSON_SCHEMA)
            return True
    except exceptions.ValidationError as e:
        print(f"ERROR validating the .json file: {e.message}")
        return False
    except Exception as e:
        print(f"ERROR reading file: {e}")
        return False
        
# Run 'terraform apply' to set up the cloud infrastructure.
def apply_terraform_config():
    bootstrap_dir = os.path.abspath(os.path.join(SCRIPT_ABS_PATH, "../terraform/iac-bootstrap"))
    terraform_dir = os.path.abspath(os.path.join(SCRIPT_ABS_PATH, "../terraform"))
    
    # Apply Terraform bootstrap
    print("Applying Terraform bootstrap configuration...")
    
    bootstrap_init = subprocess.Popen(
        ["terraform", "init", "-no-color"],
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        bufsize=1,
        cwd=bootstrap_dir,
        text=True
    )
    
    for line in bootstrap_init.stdout:
        print(line, end="")
    
    bootstrap_init_return_code = bootstrap_init.wait()
    if bootstrap_init_return_code:
        return bootstrap_init_return_code, 1
    
    bootstrap_process = subprocess.Popen(
        ["terraform", "apply", "-no-color", "-auto-approve"],
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        bufsize=1,
        cwd=bootstrap_dir,
        text=True
    )

    for line in bootstrap_process.stdout:
        print(line, end="")
        
    bootstrap_return_code = bootstrap_process.wait()
    if bootstrap_return_code:
        return bootstrap_return_code, 1
        
    # Apply Terraform main infrastructure
    main_init = subprocess.Popen(
        ["terraform", "init", "-no-color"],
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        bufsize=1,
        cwd=terraform_dir,
        text=True
    )
    
    for line in main_init.stdout:
        print(line, end="")
    
    main_init_return_code = main_init.wait()
    if main_init_return_code:
        return 1, main_init_return_code
    
    print("Applying Terraform configuration and setting up the cloud infrastructure...")
    
    main_process = subprocess.Popen(
        ["terraform", "apply", "-no-color", "-auto-approve"],
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        bufsize=1,
        cwd=terraform_dir,
        text=True
    )

    for line in main_process.stdout:
        print(line, end="")
    
    main_return_code = main_process.wait()
    if main_return_code:
        return 1, main_return_code
        
    return bootstrap_return_code, main_return_code

# Upload the json urls file to the S3 bucket
def upload_urls_to_s3(file_name, bucket_name):
    s3_object_name = os.path.basename(file_name)
    print(f"Uploading {s3_object_name} to S3 bucket '{bucket_name}'...")
    
    s3 = boto3.client('s3')
    s3.upload_file(file_name, bucket_name, s3_object_name)
    print("✓ Upload complete!")
    
def trigger_initial_deployment():
    print("Attempting to trigger initial deployment via GitHub Actions...")
    
    # Try using gh CLI first
    try:
        result = subprocess.run(
            ["gh", "workflow", "run", "deploy.yml"],
            capture_output=True,
            text=True
        )
        if result.returncode == 0:
            print("✓ Initial deployment triggered successfully!")
            return
    except FileNotFoundError:
        # gh CLI is not installed on the system
        pass

    # Fallback message if gh is missing, unauthenticated, or fails
    print("\n" + "="*60)
    print("NOTE: Could not automatically trigger GitHub Actions deployment.")
    print("To launch your application:")
    print("  1. Push a new commit to your repository, OR")
    print("  2. Run 'gh auth login' and then 'gh workflow run deploy.yml', OR")
    print("  3. Trigger the 'deploy.yml' workflow manually from the GitHub Actions tab.")
    print("="*60 + "\n")
    
def get_ec2_iam_outputs():
    print("Retrieving generated infrastructure outputs from Terraform...")

    terraform_dir = os.path.abspath(os.path.join(SCRIPT_ABS_PATH, "../terraform"))
    bootstrap_dir = os.path.abspath(os.path.join(SCRIPT_ABS_PATH, "../terraform/iac-bootstrap"))

    # Run 'terraform output -json' to get all outputs
    result = subprocess.run(
        ["terraform", "output", "-json"],
        cwd=terraform_dir,
        capture_output=True,
        text=True
    )
    
    if result.returncode != 0:
        print("ERROR: Could not retrieve Terraform outputs.")
        return None, None
    
    outputs = json.loads(result.stdout)

    ec2_instance_id = outputs.get("ec2_instance_id", {}).get("value")
    
    # Run 'terraform output -json' to get all outputs
    result = subprocess.run(
        ["terraform", "output", "-json"],
        cwd=bootstrap_dir,
        capture_output=True,
        text=True
    )
    
    if result.returncode != 0:
        print("ERROR: Could not retrieve Terraform outputs.")
        return None, None
    
    outputs = json.loads(result.stdout)

    iam_role_arn = outputs.get("iam_role_arn", {}).get("value")
    
    print("✓ Outputs extracted successfully!")
    
    return ec2_instance_id, iam_role_arn

def get_s3_bucket_name():
    terraform_dir = os.path.abspath(os.path.join(SCRIPT_ABS_PATH, "../terraform"))
    result = subprocess.run(
        ["terraform", "output", "-json"],
        cwd=terraform_dir,
        capture_output=True,
        text=True
    )
    if result.returncode != 0:
        return None
    return json.loads(result.stdout).get("s3_bucket_name", {}).get("value")

# Attempt to fetch active AWS credentials from Boto3 session or env vars as a fallback
def get_aws_credentials():
    try:
        session = boto3.Session()
        creds = session.get_credentials()
        
        if creds:
            # Boto3 found valid credentials (from env vars or ~/.aws/credentials)
            frozen_creds = creds.get_frozen_credentials()
            
            # Get Account ID using STS
            sts = session.client('sts')
            account_id = sts.get_caller_identity()["Account"]
            
            return {
                "AWS_ACCESS_KEY_ID": frozen_creds.access_key,
                "AWS_SECRET_ACCESS_KEY": frozen_creds.secret_key,
                "AWS_ACCOUNT_ID": account_id
            }
    except Exception as e:
        print(f"Warning: Could not fetch AWS credentials: {e}")
    return None

# Set GitHub secrets
def set_github_secret(secret_name, secret_value):
    print(f"Automatically setting GitHub Secret: {secret_name}...")
    try:
        process = subprocess.Popen(
            ["gh", "secret", "set", secret_name],
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True
        )
        stdout, stderr = process.communicate(input=secret_value)
        if process.returncode == 0:
            print(f"✓ Secret {secret_name} configured successfully!\n")
        else:
            print(f"Warning: Could not set secret {secret_name}: {stderr.strip()}\n")
    except Exception as e:
        print(f"Warning: Could not set secret {secret_name} automatically: {e}")
        
def sync_github_secrets():
    print("\nExtracting fresh infrastructure outputs from Terraform...")
    
    # Get EC2 instance ID and GitHub Actions IAM role ARN
    ec2_instance_id, iam_role_arn = get_ec2_iam_outputs()
    
    # Sync AWS credentials if set in local environment variables
    aws_creds = get_aws_credentials()

    if aws_creds:
        set_github_secret("AWS_ACCOUNT_ID", aws_creds["AWS_ACCOUNT_ID"])
    else:
        print("\nWARNING: Could not automatically detect AWS credentials.")
        print("Please ensure AWS_ACCOUNT_ID is set in GitHub Secrets.")
        
    print("\nUpdating GitHub Repository Secrets via GitHub CLI...")
    
    # Set dynamic infrastructure secrets
    if ec2_instance_id:
        set_github_secret("EC2_INSTANCE_ID", ec2_instance_id)
    if iam_role_arn:
        set_github_secret("AWS_IAM_ROLE", iam_role_arn)
    
# --- Main Entry Point ---

def main():
    # User inputs
    daily_report_email = input("Enter your email to receive daily uptime reports: ").strip()
    local_urls_path = str(input("Enter the path to the .json file with your urls (default: urls.json): ").strip() or "urls.json")
    print("")
    
    # Expands ~ if the user typed it explicitly in the terminal
    local_urls_path  = os.path.expanduser(local_urls_path)
    
    # Check if the email is empty
    if not daily_report_email or not re.match(r"^[^@\s]+@[^@\s]+\.[^@\s]+$", daily_report_email):
        print("ERROR: Please enter a valid email address.")
        exit(1)

    # Check if the urls file path is valid
    if not os.path.isfile(local_urls_path):
        print(f"ERROR: {local_urls_path} doesn't exist.")
        exit(1)

    # Check if the json structure is valid
    if not is_valid_json(local_urls_path):
        exit(1)

    # Write to terraform.tfvars
    tfvars_path = os.path.abspath(os.path.join(SCRIPT_ABS_PATH, "../terraform/terraform.tfvars"))
    print(f"Updating {tfvars_path}...")

    with open(tfvars_path, "w") as f:
        f.write(
            f'# terraform/terraform.tfvars\n'
            f'daily_report_email = "{daily_report_email}"\n'
        )
        
    # Apply Terraform bootstrap and main configurations
    bootstrap_return_code, main_return_code = apply_terraform_config()
    
    if bootstrap_return_code != 0:
        print(f"\nTerraform failed with exit code {bootstrap_return_code}")
        exit(1)
        
    if main_return_code != 0:
        print(f"\nTerraform failed with exit code {main_return_code}")
        exit(1)
        
    print(f"\nNOTE: Check {daily_report_email} and confirm the AWS subscription/verification email to receive daily reports.\n")
        
    created_bucket_name = get_s3_bucket_name()
    if not created_bucket_name:
        print("ERROR: Could not retrieve S3 bucket name from Terraform outputs.")
        exit(1)
        
    # Upload JSON to S3
    upload_urls_to_s3(local_urls_path, created_bucket_name)
    
    # Set GitHub secrets
    sync_github_secrets()

    # Deploy the initial Docker image to the EC2 instance
    trigger_initial_deployment()

if __name__ == '__main__':
    main()